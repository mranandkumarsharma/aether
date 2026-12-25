# Aether Runtime --- Architecture

**Version:** 0.2\
**Status:** Proposed baseline\
**Date:** 2026-12-11

## 1. Purpose

Aether is a model-agnostic runtime for building, executing, observing,
and managing AI agents. Its responsibility is not to provide
intelligence itself, but to manage the lifecycle and consequences of
agent execution.

Aether separates three concerns:

-   **Inference:** the model that reasons and proposes outputs or tool
    calls.
-   **Execution:** the runtime that validates requests, manages state,
    invokes tools, and handles failures.
-   **Deployment:** where the runtime and its agents execute: local,
    cloud, or hybrid.

The initial product is local-first for execution and storage, and
cloud-first for inference. Groq and Gemini are the first inference
providers. Local inference is optional, not a prerequisite.

## 2. Goals

1.  Run agents through a consistent runtime contract.
2.  Support Groq and Gemini without provider-specific agent logic.
3.  Execute tools through a permission-enforcing runtime.
4.  Persist execution state and provide controlled recovery.
5.  Bound concurrency and resource consumption.
6.  Expose a local API, Python SDK, and CLI.
7.  Preserve architectural paths to cloud and hybrid deployment.
8.  Make executions inspectable through structured events and logs.

## 3. Non-goals for v0.1

-   Building or hosting foundation models.
-   Requiring Ollama or any local inference process.
-   Distributed multi-region scheduling.
-   Replacing general-purpose workflow systems such as Temporal.
-   Guaranteeing exactly-once external side effects.
-   Arbitrary unrestricted shell or computer access.
-   A full desktop application or marketplace.
-   Advanced multi-agent collaboration.

## 4. Architecture principles

### 4.1 The model is a dependency, not the runtime

The execution engine depends on a normalized `ModelProvider` contract.
Provider adapters translate between this contract and each provider's
API.

### 4.2 A model request is not authorization

The model may propose a tool call. Aether validates its schema, checks
policy, obtains approval if required, and only then dispatches the tool.

### 4.3 Durable boundaries must be explicit

Aether persists state around model requests, model responses, tool
intent, tool results, approvals, and execution transitions. It does not
blindly replay arbitrary code after a crash.

### 4.4 Local-first does not mean local-only

Cloud inference sends prompts and selected context to the chosen
provider. Tool outputs and memory must be treated as data that may leave
the machine if included in model requests. Users need clear controls
over this boundary.

### 4.5 Modular monolith first

Start with one repository and one Go module. Keep subsystem interfaces
explicit, but do not create microservices or a separate Go module for
every package prematurely.

## 5. Logical architecture

``` text
                 Developer / User
                        |
             +----------+----------+
             |          |          |
          Python SDK   CLI     Future UI
             |          |          |
             +----------+----------+
                        |
                  Local HTTP API
                        |
                  AETHER DAEMON
                        |
       +----------------+----------------+
       |                |                |
  Agent Manager   Execution Engine   Scheduler
                        |
             +----------+----------+
             |          |          |
        Model Gateway Tool Runtime Memory
             |          |          |
       Groq/Gemini    Local tools  SQLite
             |
       Optional local provider
```

These are logical components inside a modular monolith in v0.1, not
separate services.

## 6. Components and responsibilities

### 6.1 Daemon and application layer

The Go daemon owns process lifecycle, configuration loading, API
startup, service wiring, graceful shutdown, and startup recovery.

### 6.2 Agent manager

Stores and validates agent definitions, versions, model settings, tool
allowlists, memory settings, and execution limits. An agent definition
is configuration; an execution is one particular run.

### 6.3 Execution engine

Owns the agent loop:

1.  Create or load an execution and session.
2.  Build the model request from instructions, conversation state, and
    allowed context.
3.  Persist the request boundary.
4.  Call the Model Gateway.
5.  Persist the response.
6.  If the response contains tool calls, validate and dispatch them
    through the Tool Runtime.
7.  Append tool results to execution context.
8.  Continue until completion, failure, cancellation, or a wait state.

The engine should use explicit state transitions, not an opaque loop
whose state exists only in memory.

### 6.4 Model Gateway

Initial adapters, in build order:

1.  Groq, through its OpenAI-compatible API.
2.  Gemini Interactions API, stateless.

OpenAI and Anthropic adapters may follow after the MVP.

A deterministic fake provider implements the same contract. It is built
first, so that the execution engine, recovery, and failure injection can
be tested without network calls or API cost.

The internal contract should normalize messages, tool schemas, tool
calls, streaming events, finish reasons, usage, cancellation, timeouts,
and provider errors.

Do not assume all providers have identical capabilities. Expose
capability descriptions and reject unsupported features clearly rather
than silently degrading behavior.

Illustrative Go interfaces:

``` go
type ModelProvider interface {
    Generate(ctx context.Context, req GenerateRequest) (GenerateResponse, error)
    Stream(ctx context.Context, req GenerateRequest) (<-chan StreamEvent, error)
}

type ProviderRegistry interface {
    Get(name string) (ModelProvider, error)
}
```

Provider adapters must not own tool execution. They return proposed tool
calls to the execution engine.

### 6.5 Tool Runtime

The Tool Runtime owns tool registration, input validation, permission
checks, approval flow, execution timeouts, output limits, and invocation
records.

A tool invocation should move through explicit states:

`REQUESTED -> AUTHORIZED -> RUNNING -> SUCCEEDED | FAILED | UNKNOWN | DENIED`

`UNKNOWN` matters: if the process crashes while an external side effect
is in flight, Aether may not know whether the operation happened. It
must not claim success or blindly retry.

A tool should declare:

-   Name and version.
-   Input schema.
-   Required capabilities.
-   Whether human approval is required.
-   Timeout and output limits.
-   Idempotency/reconciliation behavior, if supported.

MCP can be an integration protocol, but it is not a sandbox or security
boundary.

### 6.6 Scheduler and worker management

The scheduler manages queued executions, concurrency, cancellation,
deadlines, and worker capacity. Initial limits should be configurable
and conservative.

Example:

``` yaml
runtime:
  max_concurrent_executions: 3
  max_concurrent_tool_calls: 5
  max_execution_duration_seconds: 600
  max_model_iterations: 15
  max_tool_calls_per_execution: 30
```

These are example defaults to tune through testing, not promises about
hardware capacity.

### 6.7 Persistence and recovery

Use SQLite in WAL mode for local v0.1. Keep persistence behind
interfaces so cloud deployment can later use PostgreSQL.

Core records:

-   Agent
-   Session
-   Execution
-   ExecutionEvent
-   Checkpoint
-   ModelRequest / ModelResponse metadata
-   ToolInvocation
-   ApprovalRequest
-   MemoryRecord

Execution events are append-only and sequence-numbered per execution. A
checkpoint is a recoverable snapshot of execution state and references
the event sequence it includes.

Recovery procedure:

1.  Find executions that were active when the daemon stopped.
2.  Load the latest valid checkpoint.
3.  Read later events in sequence order.
4.  Reconstruct execution state.
5.  Inspect incomplete tool invocations.
6.  Resume only operations known to be safe.
7.  Mark uncertain side effects `UNKNOWN` and require reconciliation or
    user action.

SQLite is appropriate for a single-machine runtime, but it has
write-concurrency limits. Keep transactions short, avoid holding
database transactions across network calls, and measure contention
before considering a different local database.

### 6.8 Memory

Keep memory distinct from execution history.

-   **Execution history:** what happened during a particular run.
-   **Session context:** conversation/task context needed to continue a
    session.
-   **Persistent memory:** selected facts intended to inform future
    runs.

Start with structured SQLite records and explicit retention/deletion
controls. Add embeddings and vector search only when a concrete
retrieval requirement justifies them.

### 6.9 Security

Initial security requirements:

-   Bind the local API to loopback by default.
-   Authenticate local clients using an installation-scoped secret or
    equivalent mechanism.
-   Store provider credentials in the OS credential store where
    available.
-   Never log secrets or full sensitive prompts by default.
-   Enforce filesystem allowlists and path canonicalization.
-   Require approval for sensitive operations.
-   Apply network/tool policies.
-   Limit tool output size, execution time, and concurrency.
-   Treat model output, tool output, and external documents as untrusted
    data. Since 2026-12-22 the engine also acts on it: a run that has read
    text from outside asks before every call that could send or change
    something (6.10).

Python agent code should not run inside the Go daemon process. Use a
supervised child process and a documented IPC protocol, with
cancellation, deadlines, stdout/stderr handling, and resource controls.
Process separation is useful, but is not a complete sandbox. Container
isolation can be evaluated later with explicit mount and network
policies.

### 6.10 Built since v0.1 (to 2026-12-22)

This document is the original design. Larger parts built later have their own
documents:

-   **Workflows:** `docs/design-workflows.md`, the 6-WORKFLOW-ENGINE notes in
    the interview docs, and `internal/workflow`.
    -   **State:** an interpreter state per run (a stack of frames, variables,
        one cursor per lane), moved in one optimistic transaction per step.
    -   **Due times:** the runner reads only runs that are due (`due_at`, set in
        the transaction of whatever moves a run on), with a one-minute sweep
        as a safety net.
-   **File search:** `docs/design-search.md` and `internal/search`. Keyword
    search (FTS5) and embeddings, joined by Reciprocal Rank Fusion. Vectors are
    int8 in memory, scanned exactly up to 20,000 passages and kept in an HNSW
    graph above that.
-   **Replay:** `internal/replay`. A finished execution becomes a test case
    and replays with recorded answers and tool results, in a database it is
    given.
-   **Accounts:** a database and workers per account (`cmd/aetherd/tenants.go`).
    Allow-listed routes reach across (`internal/api/across.go`).
-   **Text from outside:** a guard in the engine (`internal/execution/
    outside.go`). Tools say whether their output comes from outside (mail,
    web, HTTP, MCP, past runs) and whether they are quiet. Once a run holds
    such text, every call that is not quiet asks. It is worked out from the
    run's own tool calls, earlier chat turns, and a flag the workflow runner
    sets on agent steps, so a restart decides the same way.
-   **Approvals over time:** rules (`internal/rules`) approve calls a person
    chose to allow, for 30 days, never for sending or deleting and never in a
    run holding outside text. An approval left unanswered is denied after an
    hour by a sweep in the daemon (`aetherd -approval-expiry`).
-   **Connectors:** calendar, reminders, notes and sending mail through the
    Mac's own apps (`internal/tools/mac`), reading mail from Gmail over IMAP
    (`internal/imap`; the Mail app was too slow to search a large inbox), a mail trigger for workflows, documents in search
    read in the sandbox (`internal/docs`), and the owner's phone through a
    Telegram bot (`internal/telegram`) that sends short lines and takes
    Approve or Deny. The plan and its decisions are in the private handoff.

## 7. Execution state model

Suggested states:

-   `CREATED`
-   `QUEUED`
-   `RUNNING`
-   `WAITING_FOR_MODEL`
-   `WAITING_FOR_TOOL`
-   `WAITING_FOR_APPROVAL`
-   `COMPLETED`
-   `FAILED`
-   `CANCELLED`
-   `RECOVERY_REQUIRED`

Allowed transitions must be centralized and tested. Waiting states must
be durable; they must not depend on a goroutine remaining alive.

## 8. Local API and SDK

Initial HTTP API:

``` text
POST   /v1/agents
GET    /v1/agents
GET    /v1/agents/{agent_id}
POST   /v1/agents/{agent_id}/executions
GET    /v1/executions/{execution_id}
POST   /v1/executions/{execution_id}/cancel
GET    /v1/executions/{execution_id}/events
GET    /v1/executions/{execution_id}/tool-invocations
GET    /v1/executions/{execution_id}/approvals
POST   /v1/approvals/{approval_id}/decision
POST   /v1/tool-invocations/{invocation_id}/reconcile
GET    /v1/health
```

The approval decision endpoint approves or denies one pending request. It
must be bound to the specific tool invocation and its arguments.

The reconcile endpoint records how a user resolved an `UNKNOWN` tool
invocation. It does not by itself re-run the tool.

Use Server-Sent Events for execution event streaming initially. Define
request/response schemas in `contracts/` and validate SDK types against
them where practical.

The Python SDK communicates with the daemon over the API/IPC boundary.
It must not import Go implementation details.

## 9. Deployment evolution

### Local v0.1

-   Go daemon.
-   SQLite.
-   Python SDK and CLI.
-   Groq and Gemini APIs.
-   Local tools under policy.

### Cloud stage

Do not assume the local daemon can simply be deployed as a serverless
function. Long-running executions need worker processes with explicit
lifecycle and durable coordination.

Likely cloud components:

-   Web dashboard: Vercel is suitable.
-   Control-plane API: Go service or suitable hosted API.
-   Execution workers: long-running container/worker platform.
-   Persistence: PostgreSQL.
-   Queue: managed queue or PostgreSQL-backed queue initially.
-   Artifacts: object storage.
-   Inference: model provider APIs.

Keep the control plane (identity, configuration, tenant management,
scheduling) separate from the execution plane (workers performing agent
runs). They may initially share a deployment, but their contracts should
be distinct.

### Hybrid stage

A local companion may connect outbound to the cloud using an
authenticated, encrypted connection. The cloud should request only
explicitly exposed local capabilities. Do not expose a user's filesystem
or local daemon directly to the public internet.

## 10. Repository structure

Start with one modular monorepo and one Go module:

``` text
aether/
├── cmd/
│   ├── aether/
│   └── aetherd/
├── internal/
│   ├── agent/
│   ├── execution/
│   ├── scheduler/
│   ├── worker/
│   ├── inference/
│   │   ├── groq/
│   │   └── gemini/
│   ├── tools/
│   ├── storage/
│   ├── recovery/
│   ├── security/
│   ├── memory/
│   ├── events/
│   └── api/
├── sdk/python/
├── contracts/
├── migrations/
├── tests/
├── docs/
└── go.mod
```

Extract a component into a separate repository only when there is a
concrete need for independent ownership, access control, release
cadence, or reuse. Stable boundaries are API and package contracts, not
folder names.

## 11. Testing and quality strategy

Required tests:

-   Provider contract tests for Groq and Gemini adapters.
-   Execution state transition tests.
-   Tool schema and permission tests.
-   Cancellation and timeout tests.
-   Restart and recovery tests at every durable boundary.
-   Crash injection during tool execution.
-   Idempotency and `UNKNOWN` outcome tests.
-   API/SDK compatibility tests.
-   Resource saturation and long-running execution tests.
-   Secret-redaction and path traversal tests.

A key reliability test is to terminate the daemon at each persisted
boundary, restart it, and verify that the execution resumes safely or
enters an explicit recovery-required state.

## 12. MVP delivery sequence

Each step ends with something that can be run and tested. Tests, local
API authentication, path validation, and secret redaction are built with
the feature that needs them, not added at the end.

### Step 0 --- Setup

-   Go, `uv`, and a supported Python version.
-   Git repository and Go module.

**Done when:** an empty project builds and tests.

### Step 1 --- Skeleton

-   Go daemon, config, logging.
-   Local HTTP API with client authentication.
-   SQLite schema and migrations.
-   Agent/session/execution records.
-   Execution state machine and event journal.
-   Model Gateway contract and fake provider.
-   Minimal CLI to start and inspect executions.

**Done when:** a run survives killing and restarting the daemon.

### Step 2 --- First provider and tool loop

-   Groq adapter.
-   Tool registry and schema validation.
-   Tool loop with a read-only filesystem tool restricted to allowed
    paths.

**Done when:** an agent answers questions about permitted files.

### Step 3 --- Second provider

-   Gemini adapter.
-   Shared provider contract tests.
-   Event streaming over SSE.

**Done when:** the same agent runs on both providers.

### Step 4 --- Safety and recovery

-   Permission and approval flow, including CLI approval.
-   A write tool.
-   Checkpoints and startup recovery.
-   `UNKNOWN` outcome handling and reconciliation.
-   Crash/failure injection tests at every durable boundary.

**Done when:** a crash never causes a blind retry of a side effect.

### Step 5 --- Developer experience

-   Python SDK and custom Python tools.
-   Fuller CLI and execution inspection.
-   Concurrency and resource limits.
-   Integration tests, examples, documentation.

**Done when:** the developer example in `product.md` works.

The initial target is four weeks, which is tight for this scope. If time
runs short, move the target date rather than dropping safety or recovery
work. Security hardening continues beyond the MVP.

### After the MVP: v0.3

A local web dashboard, workflows, and an MCP client are built. Workflows have
since grown branches, loops, variables, waiting, error handlers, tool steps, and
timers; see `design-workflows.md`.
Their design is in `design-v0.3.md`. New packages: `internal/ui`,
`internal/workflow`, `internal/mcp`.

Further built-in tools were added, with these rules:

-   Settings for a tool (folders, sites, commands, skills) are grants stored
    on the agent. A setting no tool uses is rejected.
-   `web_fetch` refuses non-public addresses at connect time.
-   `run_command` runs fixed commands only; no agent may write to its folder.
    Each runs under a `sandbox-exec` profile (`internal/tools/command/sandbox.go`):
    writes only in its folder, temporary folders and build caches; no reads of
    Aether's data or credential stores; network to loopback only. Folders are
    profile parameters, never text in it. Without `sandbox-exec` the command is
    not run.
-   `git_log` and `git_show` read committed history, with repository settings
    that run programs switched off.
-   `remember` needs approval, because it steers later runs.
-   `move_file` and `trash_file` never replace or delete: a taken name is
    refused atomically, and removed files go to the Trash. `move_file` needs
    read access to the folder moved from, or moving would be a way to read.

Decided after the security review (`security-review.md`):

-   The token travels only over a socket in the data directory.
-   Every approval summary is made visible in one place, before it is stored.
-   Anything a program's arguments name counts as its code, which no agent may
    write. A directory argument counts too.
-   Every `web_fetch` is approved.

## 13. MVP acceptance criteria

1.  An agent can be defined and invoked through the Python SDK.
2.  The same agent contract can use Groq or Gemini.
3.  Tool calls are executed by Aether, not directly by the model
    provider.
4.  Tool permissions are checked by the runtime.
5.  Execution events are inspectable.
6.  The daemon can restart without losing persisted history.
7.  Safe incomplete executions recover; uncertain side effects are
    surfaced explicitly.
8.  Concurrency and execution limits are enforced.
9.  No local LLM is required.
10. API keys and sensitive data are not leaked in logs.

## 14. Open decisions

Resolve these before implementation becomes broad. The step in
parentheses is the latest point at which each must be decided.

-   Provider capability negotiation. Both adapters support everything the
    engine uses so far, so decide this when a feature differs.
-   Event retention and deletion (step 5).

Decided in step 1:

-   **Local API authentication:** a random installation token in an
    owner-only file, sent as a bearer token. Details in `contracts/api.md`.
-   **Event versioning:** each event stores a `schema_version`. Changes
    within a version are additive.
-   **Interrupted model requests:** these are sent again on restart,
    because they have no external side effects. The provider may bill
    them twice. A response already persisted is reused.
-   **Package layout:** recovery and event types live in
    `internal/execution` until they need packages of their own.

Decided in step 2:

-   **Provider credentials:** an environment variable, otherwise the
    macOS Keychain.
-   **Platform:** macOS only for now. Linux is not a target.
-   **File access:** allowed directories are part of the agent definition.
    Hidden names, symbolic links, and Aether's data directory are refused.
-   **Interrupted tool calls:** a read-only call is repeated after a
    restart. Any other becomes `UNKNOWN`.
-   **Context size:** only the most recent tool results are sent back to
    the model, within a byte limit. The stored history keeps all of them.

Decided in step 5:

-   **Custom tools** run in a process the daemon supervises, one per
    call, as described in `contracts/worker.md`. Process separation is not
    a sandbox.
-   **Agent loop:** managed by Aether. Python supplies tools, not steps.
-   **Registration:** the SDK sends each tool's schema and file. The
    daemon pins the file's hash; a changed file needs registering again,
    which creates a new agent version.
-   **Tool code is not writable:** no agent's write folders may overlap
    any agent's tool code, including earlier versions.
-   **Approval by default:** custom tools need it unless marked
    read-only.

Decided in step 4:

-   **Approvals:** one per tool invocation, bound to its arguments and to
    the file's contents at the time of asking. Waiting is durable, does
    not expire, and does not count against the duration limit.
-   **Approval UX:** the CLI shows the difference and asks; only an
    explicit yes approves.
-   **Checkpoints:** none yet. State is rebuilt from the event journal,
    tool invocations, and approvals, which the execution limits keep
    small. Add checkpoints when rebuilding becomes costly.
-   **Unknown outcomes:** a person reconciles them. Aether reports how the
    file compares but does not decide, and never repeats the call.
-   **Writes:** atomic replacement, so a file holds either the old or the
    new contents.

Decided in step 3:

-   **Provider state:** a provider may return opaque data, such as Gemini's
    reasoning signatures. Aether stores it with the response, returns it
    unchanged, and leaves it out of the public API.
-   **Streaming:** execution events are streamed over SSE by reading the
    journal. Token-by-token model streaming (`Stream`) is not implemented.
-   **Shared adapter code:** `internal/inference/httpapi` holds the
    networking rules, and `internal/inference/inferencetest` the contract
    every adapter must pass.

## 15. Architectural summary

Aether is a local-first, model-agnostic agent runtime. It separates
inference from execution, treats tool authorization as a runtime
responsibility, and makes execution state durable through explicit
events and checkpoints.

The initial implementation is a modular Go daemon with a Python SDK,
SQLite persistence, Groq and Gemini adapters, and controlled local
tool execution.

The cloud and hybrid versions should grow from stable contracts rather
than forcing a premature distributed architecture into the first
release.
