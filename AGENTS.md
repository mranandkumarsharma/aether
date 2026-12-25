# AGENTS.md --- Instructions for AI Coding Agents

This file defines how AI coding agents should work in the Aether
repository.

## 1. Project context

Aether is a model-agnostic runtime for executing, observing, and
managing AI agents.

Core product decisions:

-   Local-first execution and storage in the initial release.
-   Cloud-first inference, through Groq first and Gemini second.
-   Local inference is optional; never make Ollama a required
    dependency.
-   Go is the primary runtime language.
-   Python is the initial agent SDK language.
-   SQLite WAL is the initial local persistence backend.
-   One modular monorepo and one Go module initially.
-   Cloud and hybrid deployment are future targets; preserve clean
    contracts without prematurely implementing distributed
    infrastructure.

Read `docs/architecture.md` before making architectural changes. Read
`docs/product.md` to understand product goals and scope. Design docs for the
larger parts: `docs/design-workflows.md` (the workflow engine, lanes, due
times), `docs/design-search.md` (file search: words, meaning, HNSW), and
`contracts/api.md` for every route, including the cross-account ones.

## 2. Engineering principles

1.  Prefer simple, explicit designs over speculative abstractions.
2.  Keep the runtime a modular monolith until independent deployment is
    justified.
3.  Keep provider-specific code behind the Model Gateway.
4.  Keep tool execution and authorization inside Aether.
5.  Persist state at explicit durability boundaries.
6.  Never claim exactly-once external side effects.
7.  Treat uncertain external operations as `UNKNOWN` and reconcile them.
8.  Bound concurrency, timeouts, payload sizes, and resource
    consumption.
9.  Make failure behavior observable and testable.
10. Do not add infrastructure or dependencies without a concrete
    requirement.

## 3. Dependency boundaries

-   The execution engine depends on the `ModelProvider` interface, not
    provider SDKs directly.
-   Provider adapters must not execute tools.
-   Model output is untrusted input. Tool calls must be schema-validated
    and authorized.
-   Tool implementations must not bypass Tool Runtime permission checks.
-   The Python SDK communicates with the daemon through documented
    API/IPC contracts. It must not depend on Go internals.
-   Storage implementations must sit behind interfaces where that
    provides a real portability boundary.
-   Avoid circular package dependencies.
-   Keep domain types independent of HTTP handlers and provider SDK
    types.

Before introducing a new package, explain its responsibility and
dependency direction. `docs/modules.md` maps the packages, and
`tests/architecture_test.go` enforces what each may import.

## 4. Reliability rules

-   Do not hold database transactions open across network or
    model-provider calls.
-   Persist execution transitions before treating them as durable.
-   Use monotonically increasing event sequence numbers per execution.
-   Make state transitions explicit and validate allowed transitions
    centrally.
-   Give tool invocations stable IDs.
-   Use idempotency keys where the target system supports them.
-   Do not automatically retry non-idempotent operations after an
    uncertain outcome.
-   Handle cancellation, deadlines, provider timeouts, and tool
    timeouts.
-   Startup recovery must inspect incomplete invocations and distinguish
    safe-to-resume work from uncertain side effects.
-   A goroutine or in-memory queue is not durable state.

## 5. Security rules

-   Never commit API keys, tokens, passwords, or real user secrets.
-   Never print credentials in logs, errors, test snapshots, or
    examples.
-   Prefer OS credential stores for provider credentials.
-   Bind local services to loopback by default.
-   Validate and canonicalize filesystem paths before access.
-   Enforce allowlists and explicit tool capabilities.
-   Treat prompts, model outputs, tool outputs, files, and external
    content as untrusted data.
-   Do not interpret model-generated text as permission.
-   Require approval for sensitive operations according to policy.
-   Apply timeouts and output limits to tools.
-   MCP is an integration protocol, not a sandbox.
-   Process isolation and containers are not automatically complete
    security boundaries.

Rules added with later features:

-   **File search** never indexes files that may hold secrets, hidden files,
    or Aether's own data (`internal/search/files.go`), and filters every search
    by the folders the calling agent may read, at search time.
-   **A folder's text goes to a cloud embedding model** only when an admin
    chooses one; it is recorded in the audit log.
-   **Across accounts,** only the allow-listed routes in `internal/api/across.go`
    are served, and who may answer a step is decided in one place
    (`api.MayAnswer`), inside the handlers.
-   **A replay runs nothing:** its tools return recorded results and refuse any
    call the recorded run did not make (`internal/replay`).
-   **A web page watch** is approved once for its whole bound (address, how
    often, how long); `web_fetch` itself still asks every time.
-   **The Telegram bridge** (`internal/telegram`) sends only short lines
    (`telegram.Line`: tool and target, never bodies or contents; bot chats go
    through Telegram's servers), listens only to the chat paired with a code,
    and leaves sending and deleting to the page (`telegram.PageOnly`). It is
    the owner's account only. `notify` reaches the phone only with
    `phone: true`; such a call is not quiet (`toolkit.Tool.Loud`). Tests use a stand-in Bot API
    (`AETHER_TELEGRAM_URL`); under `AETHER_TEST_MODELS=1` the daemon never
    calls the real one.
-   **Mail is read over IMAP** (`internal/imap`), and only read: `EXAMINE` and
    `BODY.PEEK`, never `SELECT`, `STORE` or anything that changes mail. Tests
    use `imap/imaptest`; under `AETHER_TEST_MODELS=1` the daemon never opens the
    Keychain or reaches a real mail server.
-   **Approval rules** (`internal/rules`, `Engine.ruleFor`): never for
    sending or deleting, nor for tools Aether does not vouch for, and never
    used for an agent's call in a run holding outside text. Keep `rules.never`
    and `telegram.pageOnly` in step.
-   **Text from outside** (`Outside` tools: mail, web, HTTP, MCP, past runs):
    once an execution holds some, every call that is not `Quiet` asks
    (`internal/execution/outside.go`). It is worked out from the execution's
    tool calls, earlier chat turns, and `executions.held` (set for a
    workflow's agent steps). A new tool is neither quiet nor from outside until
    `internal/tools/outside_test.go` says so; mark it quiet only if it changes
    nothing and sends nothing off the Mac.

If a task weakens a security boundary, stop and explain the risk before
implementing it.

## 6. Go conventions

-   Use idiomatic Go and the standard library where practical.
-   Pass `context.Context` explicitly to operations that can block.
-   Avoid global mutable state.
-   Return wrapped errors with useful context; do not swallow errors.
-   Keep interfaces small and owned by the consumer where appropriate.
-   Avoid premature generic frameworks.
-   Use structured logging and redact sensitive values.
-   Ensure goroutines have clear ownership and shutdown behavior.
-   Add tests for concurrency and cancellation behavior.
-   Run `gofmt` on changed Go files.

## 7. Python SDK conventions

-   Keep the SDK thin: it should communicate with the daemon, not
    duplicate the runtime.
-   Define typed request and response models.
-   Give network operations explicit timeouts.
-   Surface daemon and execution errors clearly.
-   Support cancellation where the API allows it.
-   Keep public SDK interfaces documented and versioned.
-   Add pytest coverage for serialization, API behavior, and error
    handling.

## 8. API and contract changes

-   Treat API schemas and SDK contracts as compatibility surfaces.
-   Prefer additive changes.
-   Version breaking changes explicitly.
-   Update contract documentation and examples in the same change.
-   Add compatibility tests when changing serialization or event
    payloads.
-   Do not expose internal database structs directly as public API
    types.

## 9. Testing requirements

For every behavior change:

-   Add focused unit tests.
-   Add integration tests when crossing subsystem boundaries.
-   Test failure paths, not only success paths.
-   Test cancellation and timeout behavior for blocking operations.
-   Test restart recovery for changes to durable execution.
-   Add regression tests for fixed bugs.

Aether's own test tools:

-   **Test models only.** `AETHER_TEST_MODELS=1` gives `fake:*` models,
    including `fake:embed` for search; tests never call Groq, Gemini or Ollama.
-   **The page test** (`tests/browser/page_test.py`) drives every screen against
    a temporary daemon; add a section for any change to the page.
-   **Saved replay cases** in `internal/replay/testdata/cases` guard the agent
    loop; `go test ./internal/replay -make-cases` records them again.
-   **`TestLoad`** in `internal/workflow` fails if the runner reads more than two
    runs per step. **`TestARunSurvivesTheRunnerDyingAtEveryMove`** kills the
    runner at every move.
-   **Slow tests shrink under `-race`** (`internal/search/race_on_test.go`), so
    CI stays quick; run them bigger with their flags, such as `-hnsw-size
    100000`.

Before marking work complete, run the relevant formatters, linters, and
tests. If a command cannot be run, state that clearly rather than
claiming it passed.

Important failure-injection scenarios include crashes:

-   Before and after a model request.
-   After a model response but before persistence.
-   Before a tool starts.
-   During a tool call.
-   After a tool side effect but before recording the result.
-   During checkpoint creation.

## 10. Scope control

The initial release does not include:

-   Distributed multi-machine scheduling.
-   Kubernetes orchestration.
-   A mandatory local model.
-   A desktop UI. A local web dashboard is in scope from v0.3.
-   A distributed or general-purpose workflow engine. A bounded local one is in
    scope: steps in blocks, variables, conditions, loops, waiting, error
    handlers, tool steps, and timers; see `docs/design-workflows.md`. Code in
    a definition is in scope only as the `run_python` tool (admins' agents,
    sandboxed: no network, no file changes, reads only its agent's folders),
    as the owner decided on 2026-12-21. Parallel branches are in scope only as
    the `parallel` step: whole saved workflows run as child runs, waited for
    together. Triggers from outside the machine are not.
-   Arbitrary unrestricted shell execution.
-   Advanced multi-agent collaboration.
-   A plugin marketplace.

Do not implement deferred features unless the user explicitly changes
scope.

## 11. Required workflow for coding tasks

1.  Inspect relevant code and documentation before editing.
2.  Identify the owning subsystem and existing patterns.
3.  State a short implementation plan for non-trivial changes.
4.  Make the smallest coherent change.
5.  Add or update tests.
6.  Run relevant checks.
7.  Update docs and examples if contracts or behavior changed.
8.  Summarize changed files, design decisions, tests run, and known
    limitations.

Do not rewrite unrelated files or introduce broad refactors as a side
effect of a focused task.

## 12. Definition of done

A task is complete only when:

-   The implementation matches the requested behavior.
-   Relevant tests are added and pass, or failures are reported
    honestly.
-   Errors and cancellation are handled.
-   Security and durability implications are considered.
-   Public contracts and docs are updated where needed.
-   No secrets or generated artifacts are accidentally committed.
-   Remaining limitations are stated.

When uncertain about a product or architectural decision, consult the
architecture and product documents. If the documents do not resolve it,
present the trade-off instead of silently inventing a requirement.
