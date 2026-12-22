# Aether --- Product Explanation and Build Plan

**Version:** 0.1\
**Status:** Product proposal\
**Audience:** Founders, contributors, developers, early adopters

## 1. What is Aether?

Aether is a model-agnostic runtime for AI agents.

It provides the infrastructure needed to run agents reliably: execution
lifecycle, tool orchestration, permissions, persistence, recovery,
resource controls, and observability.

Aether does not need to provide its own LLM. Users can bring their
preferred model provider, starting with Groq and Gemini. Local
inference can be added as an optional backend, but users should not need
to download or operate a large model to use Aether.

**Short proposition: The model thinks. Aether manages what happens
next.**

### What exists now (2026-12-22)

-   **Agents:** chats with tools that ask before changing anything,
    workflows (branches, loops, lanes, approvals, questions, timers, webhooks,
    folder, mail and web page watches), and search over your own files,
    PDFs and Word documents included, by words and meaning.
-   **Your Mac and phone:** mail (read, draft, send with approval) and
    calendar (add, change, delete, free time) through the Mac's own apps, and
    approvals on the phone through a Telegram bot.
-   **Safety:** a run that has read a mail or a web page asks before anything
    that could send or change; rules let routine calls run without asking
    for 30 days; an approval left unanswered is denied after an hour.
-   **Running it:** accounts with two-step sign-in and an audit log,
    replayable test cases from real runs, and evaluations (`aether eval`,
    `aether eval search`).
-   **Interfaces:** a web page, a CLI and a Python SDK.
-   **Not yet:** a published release (a Homebrew formula and release build
    exist, held back by the owner), a run against real models for quality,
    web search, and a security review by a person.

The README's "Current limitations" is the honest list.

## 2. The problem

Building a demo agent is relatively easy. Operating an agent reliably is
much harder.

Developers quickly run into questions:

-   What happens if the process crashes halfway through a task?
-   How do I know whether a tool call actually completed?
-   How do I prevent a model from accessing files it should not access?
-   How do I inspect why an agent failed?
-   How do I change model providers without rewriting the application?
-   How do I limit concurrency and resource usage?
-   How do I keep an agent running while waiting for a person or an
    external event?
-   How do I move an agent from local development to a hosted
    environment?

Frameworks often help developers define agent behavior. Aether focuses
on the operational runtime around that behavior.

## 3. Who is it for?

### Primary: AI application developers

Developers building agents who need a consistent execution environment
instead of implementing persistence, tool dispatch, permissions, and
recovery themselves.

### Secondary: Technical end users

People who want to run useful agents on their own machines, control
which local capabilities they can access, and inspect what those agents
do.

The initial release should prioritize developers. A polished end-user
experience can follow once the runtime is reliable.

## 4. Product principles

### Model independence

Users choose a supported provider: Groq and Gemini first, with others
such as OpenAI and Anthropic possible later. Aether's core execution
behavior should not depend on one provider's SDK.

### Local control

In the initial product, the runtime, tools, and execution history
operate locally. Users decide what context is sent to cloud inference
providers.

### Durable execution

Aether records meaningful state transitions and tool invocation
outcomes. It supports recovery from known durable boundaries and makes
uncertain outcomes explicit.

### Safe tool use

Models propose actions; Aether authorizes and executes them. Tool
permissions are enforced outside the model.

### Observable behavior

Users should be able to inspect executions, model calls, tool calls,
approvals, failures, and resource usage.

### Portable architecture

The same core contracts should support local execution first and create
a path to hosted cloud execution later.

## 5. What Aether is --- and is not

Aether is:

-   An agent execution runtime.
-   A model-provider abstraction.
-   A controlled tool execution environment.
-   A persistence and recovery layer.
-   An operational interface for inspecting agent behavior.
-   A foundation that can evolve toward local, cloud, and hybrid
    deployment.

Aether is not:

-   A foundation model.
-   Just another chat UI.
-   Merely a wrapper around OpenAI or Claude.
-   A prompt library.
-   A replacement for every workflow orchestration system.
-   A guarantee that arbitrary external side effects happen exactly
    once.

## 6. What could make it different?

No individual feature below is unique on its own. The product
opportunity is to combine them behind a coherent, portable runtime.

### 6.1 One agent contract across model providers

An agent should not need a rewrite when switching between supported
inference providers.

### 6.2 Execution as a first-class concept

Executions have identities, states, events, checkpoints, tool invocation
records, cancellation, and recovery behavior. They are not just a
sequence of chat messages.

### 6.3 Tool permissions independent of model behavior

A model cannot grant itself access. The runtime applies policies and
approvals before dispatch.

### 6.4 Local-first with a path to cloud

Developers can begin locally without adopting a cloud platform. Later,
Aether can provide hosted workers and a dashboard using compatible
contracts.

### 6.5 Potential hybrid capability

A future local companion could expose explicitly approved local tools to
a cloud-hosted agent over an authenticated outbound connection. This is
a potential differentiator, but it is not part of the first MVP and
requires careful security design.

## 7. Alternatives and positioning

Aether overlaps with several established categories:

-   Workflow orchestration systems such as Temporal focus on durable
    workflow execution.
-   Agent frameworks such as LangGraph focus on agent state and
    orchestration.
-   Stateful agent platforms such as Letta focus on persistent agent
    memory.
-   Cloud agent and application platforms provide hosted execution
    environments.
-   Model providers offer their own APIs and tool-calling mechanisms.

Aether should not claim that these products lack reliability, memory,
tools, or deployment capabilities. Instead, investigate where developers
experience friction when combining local execution, multiple model
providers, runtime-enforced permissions, and durable operations.

The differentiation hypothesis must be validated with interviews and
hands-on comparisons before being presented as a proven market gap.

## 8. Product experience

A developer should be able to:

1.  Install the Aether daemon and SDK.
2.  Configure a model provider credential securely.
3.  Define an agent and its permitted tools.
4.  Run the agent locally.
5.  Inspect execution events and tool calls.
6.  Approve or deny sensitive actions.
7.  Restart the daemon and recover supported incomplete executions.
8.  Later deploy to a hosted Aether environment without rewriting agent
    logic.

Illustrative developer experience:

``` python
from aether import Agent, tool

@tool(read_only=True)
def search_notes(query: str):
    """Search the user's permitted notes."""
    ...

agent = Agent(
    name="notes-assistant",
    model="groq:openai/gpt-oss-120b",
    tools=[search_notes],
)

# The daemon imports this file to run the tool, so guard the entry point.
if __name__ == "__main__":
    result = agent.run("Find my notes about the runtime design")
    print(result.output)
```

A tool needs approval before each call unless it is marked read-only.

Illustrative CLI:

``` bash
aether daemon start
aether agent list
aether run notes-assistant
aether execution inspect <execution-id>
```

The Python API above is implemented. `aether daemon start` is not: start the daemon with `aetherd`.

## 9. Build strategy

Build in stages. Do not build the local runtime, cloud platform, desktop
application, and hybrid networking simultaneously.

### Stage 1 --- Aether Core

**Goal:** Prove that Aether can execute an agent locally using cloud
inference.

Build:

-   Go daemon.
-   Local HTTP API.
-   Python SDK.
-   Groq and Gemini adapters.
-   Model Gateway.
-   Agent/session/execution lifecycle.
-   SQLite persistence.
-   Event journal.
-   Tool registry.
-   Restricted filesystem tool.
-   Permission and approval flow.
-   Recovery for supported durable boundaries.
-   CLI and structured logs.

Success means a developer can run an agent, inspect its activity, and
restart the daemon without losing execution history.

### Stage 2 --- Developer-ready runtime

**Goal:** Make the core usable by developers beyond the original author.

Build:

-   Stable API and event schemas.
-   SDK packaging and versioning.
-   Better error reporting.
-   Provider capability handling.
-   More tool integrations.
-   Resource limits and cancellation.
-   Documentation and examples.
-   Security review.
-   Reproducible installation and upgrades.

### Stage 3 --- Aether Cloud

**Goal:** Host agent executions online.

Likely components:

-   Web dashboard, potentially hosted on Vercel.
-   Authentication and tenant management.
-   Control-plane API.
-   Long-running Go execution workers.
-   PostgreSQL for shared durable state.
-   Queue or durable work dispatch.
-   Object storage for artifacts.
-   Usage and billing instrumentation.

Vercel is a good candidate for the dashboard and potentially parts of
the control plane. Do not assume serverless functions are suitable for
every long-running worker. Evaluate execution duration, process
lifecycle, streaming, and resource requirements of the selected hosting
platform.

### Stage 4 --- Aether Hybrid

**Goal:** Allow cloud agents to use explicitly approved local
capabilities.

Build only after local and cloud execution are independently reliable:

-   Local companion process.
-   Outbound authenticated connection.
-   Capability registration and revocation.
-   User approvals.
-   Secure request routing.
-   Audit trail.
-   Clear data-transfer controls.

Never expose a user's local filesystem or daemon directly to the public
internet.

## 10. Initial technical choices

  Area              Initial choice
  ----------------- -------------------------------------------------
  Runtime           Go
  SDK               Python
  Inference         Groq and Gemini APIs
  Local inference   Optional future adapter
  Local database    SQLite WAL
  Local API         HTTP
  Streaming         Server-Sent Events
  Tools             Native interfaces; MCP integration where useful
  Repository        Modular monorepo
  Cloud UI          Next.js / Vercel candidate
  Cloud workers     Long-running container platform
  Cloud database    PostgreSQL

## 11. What to measure

### Developer experience

-   Time from installation to first successful agent run.
-   Time to integrate a custom tool.
-   SDK/API compatibility across releases.

### Reliability

-   Successful completion rate.
-   Recovery success rate for supported failure cases.
-   Number of executions left in ambiguous states.
-   Duplicate side effects caused by retry behavior.

### Performance and resource use

-   Runtime idle memory and CPU.
-   Execution overhead excluding model latency.
-   Concurrent execution capacity on representative machines.
-   Database contention and event write latency.

### Cost and provider flexibility

-   Model usage and cost visibility.
-   Provider switching effort.
-   Provider failure and timeout handling.

## 12. Risks

  -----------------------------------------------------------------------
  Risk                                Mitigation
  ----------------------------------- -----------------------------------
  Scope becomes too broad             Ship local core before cloud and
                                      hybrid

  Provider APIs differ                Capability-aware adapters and
                                      contract tests

  Recovery duplicates side effects    Idempotency, reconciliation,
                                      explicit unknown state

  Tool execution is unsafe            Least privilege, approvals, output
                                      limits, isolation work

  Python processes consume resources  Worker limits, timeouts, supervised
                                      lifecycle

  SQLite becomes a bottleneck         Measure; keep storage abstraction
                                      and move cloud to PostgreSQL

  Cloud deployment becomes complex    Separate control and execution
                                      planes

  Differentiation is weak             Interview developers and compare
                                      real workflows
  -----------------------------------------------------------------------

## 13. First build target

1.  **Setup:** tools, repository, Go module.
2.  **Skeleton:** daemon, local API, SQLite, state machine, event
    journal, fake model provider.
3.  **First provider:** Groq, tool-call loop, restricted read-only
    filesystem tool.
4.  **Second provider:** Gemini, provider contract tests, event
    streaming.
5.  **Safety and recovery:** approvals, write tool, checkpoints, failure
    injection.
6.  **Developer experience:** Python SDK, custom tools, CLI, resource
    limits, documentation and demo.

The initial target is four weeks for a narrow, demonstrable MVP, which is
tight. Security hardening and production readiness continue beyond the
initial milestone. See `architecture.md` section 12 for completion
criteria.

## 14. Product statement

Aether gives developers a reliable place to run AI agents.

It separates model inference from execution, puts tools behind
runtime-enforced permissions, preserves execution history, and provides
a path from local development to hosted deployment.

**The model thinks. Aether manages what happens next.**
