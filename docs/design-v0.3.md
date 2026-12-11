# Aether v0.3 design: dashboard, workflows, and MCP

**Status:** implemented.\
**Date:** 2026-12-11\
**Builds on:** `architecture.md`

## 1. Overview

``` text
   CLI      Python SDK      Web dashboard (new)
    \           |            /
     \          |           /
          Local HTTP API  (loopback only)
                |
   +------------+-------------+
   |                          |
Workflow runner (new)     Execution engine ---- Model Gateway ---- Groq / Gemini
   | creates executions       |
   +------------------------> |
                         Tool Runtime
                    /          |          \
              File tools   Python workers   MCP client (new)
                                               |
                                          MCP servers (stdio)
                |
             SQLite
```

Rules that do not change:

-   A model proposes; Aether authorizes and executes.
-   Anything that can change something needs approval unless the user, not
    the model or a server, marked it read-only.
-   State is persisted before it is relied on.
-   An uncertain side effect is `UNKNOWN` and is never repeated automatically.

New packages and dependency direction:

| Package             | Responsibility                       | Depends on |
| ------------------- | ------------------------------------ | ---------- |
| `internal/ui`       | Static pages and browser sessions    | nothing in Aether |
| `internal/workflow` | Definitions, runs, step transitions  | `execution`, `agent` |
| `internal/mcp`      | MCP client over stdio                | standard library |

`tools` uses `mcp`; `api` uses `workflow` and `ui`. Nothing depends on `api`.

## 2. Web dashboard

### Scope

-   List of runs, with state and time.
-   Run detail: live timeline, tool calls, output.
-   Approve or deny, showing the same difference or arguments as the CLI.
-   Resolve `UNKNOWN` calls.
-   Start a run; view agents and workflows.

Not included: creating agents, adding MCP servers, or editing workflows.
Those grant access, so they stay on the command line.

### Technology

Plain HTML, CSS, and JavaScript embedded in the daemon with `go:embed`. No
Node.js, build step, or external scripts. The page polls the API every 1.5
seconds, which is simpler than streaming and enough for one local user.

### Security

A browser makes the local API reachable by web pages, so this is the riskiest
of the three features.

-   **Sign-in:** `aether ui` uses the installation token to get a single-use
    code that expires in 60 seconds, and opens the browser with it. The page
    exchanges it for a session, kept in the tab's `sessionStorage` and sent
    in a header. The token itself never reaches the browser. A cookie is
    deliberately not used: browsers send cookies for `127.0.0.1` to every
    port, so another local web server could receive it.
-   **Token:** the CLI and SDK use a socket in the data directory; the TCP
    port the browser uses refuses the installation token.
-   **Least privilege:** a session may read, start, cancel, approve, and
    reconcile. It cannot create agents, add servers, or delete anything.
-   **Cross-site requests:** nothing is sent automatically by the browser,
    and a request with another `Origin` is refused.
-   **DNS rebinding:** requests whose `Host` is not the loopback address are
    refused.
-   **Script injection:** model output, tool output, and file contents are
    shown as text only, never as HTML. A strict Content-Security-Policy allows
    only the daemon's own files. Injected script could otherwise approve the
    model's own requests.
-   Sessions end when the daemon stops.

### API additions

`POST /v1/ui/codes` (token only), `POST /v1/ui/sessions`, `GET /ui/*`.

## 3. Workflows

> **Superseded.** Workflows can now branch, repeat, wait, call tools, and run on
> a timer. See `design-workflows.md`. What follows describes the first version,
> which was a fixed list of steps.

A workflow is a fixed list of steps run in order. It is not a general-purpose
workflow engine.

``` json
{
  "name": "release-note",
  "steps": [
    {"id": "research", "type": "agent", "agent": "searcher",
     "input": "Find the changes about {{input}}"},
    {"id": "check", "type": "approval",
     "message": "Use these findings?\n{{steps.research.output}}"},
    {"id": "write", "type": "agent", "agent": "writer",
     "input": "Write a note to drafts/note.md from: {{steps.research.output}}"}
  ]
}
```

First version: `agent` and `approval` steps. Templates substitute `{{input}}`
and earlier step outputs as plain text; there is no expression language. No
branching, loops, parallel steps, schedules, or nested workflows.

### Execution and recovery

-   Each agent step is an ordinary execution, with its own permissions,
    approvals, history, and limits.
-   The step record and its execution are created in one transaction, unique
    per run and step, so a crash cannot start a step twice.
-   The definition and agent versions are fixed when a run starts.
-   Progress is read from the database; no goroutine holds a waiting run.
-   A failed step fails the run. Steps are never retried automatically,
    because a step may already have changed something.
-   A step needing approval or recovery leaves the run waiting.

States: `RUNNING`, `WAITING_FOR_APPROVAL`, `COMPLETED`, `FAILED`, `CANCELLED`.

A step output is untrusted text. It cannot widen the next agent's permissions,
but it can try to influence that agent, so an approval step before a writing
step is advisable.

### Data and API

Tables `workflows` (versioned), `workflow_runs`, `workflow_steps`.

`PUT|GET /v1/workflows`, `POST /v1/workflows/{id}/runs`,
`GET /v1/workflow-runs[/{id}]`, `POST /v1/workflow-runs/{id}/cancel`,
`POST /v1/workflow-runs/{id}/decision`.

CLI: `aether workflow add FILE`, `aether workflow run NAME INPUT`.

## 4. MCP

Aether is an MCP **client**: agents use tools from MCP servers. Aether does
not act as an MCP server.

### Adding a server and granting tools

``` bash
aether mcp add notes -- /path/to/server --flag
aether mcp tools notes
aether agent create -name helper -model groq:openai/gpt-oss-120b \
    -mcp notes/search -mcp notes/create
```

Adding a server runs a program on this machine, so only the command line can
do it. Agents name each tool; there is no "all tools" grant. The model sees
`notes__search`.

### Protocol

-   Transport: stdio only. Remote HTTP servers and OAuth come later.
-   Version 2026-07-28, which is stateless. A server that does not answer
    `server/discover` is spoken to with the older `initialize` handshake.
-   Used: `tools/list` and `tools/call`. Resources, prompts, sampling,
    elicitation, and results asking for more input are not supported; such a
    result fails the call.

### Safety

-   **Approval for every call**, unless the user marks that tool read-only.
    A server's `readOnlyHint` is a claim and is ignored.
-   **Pinned definitions:** the hash of each granted tool's name, description,
    and schema is stored on the agent. If a server changes them, calls are
    refused until the agent is registered again.
-   Descriptions and results are untrusted input.
-   One process per call, killed with its children on timeout, with a minimal
    environment. Secrets a server needs are named in its configuration and
    read from the Keychain.
-   Arguments are validated against the tool's JSON Schema. This needs a
    schema library, with remote references disabled.

**An MCP server is not restricted by Aether's folder rules and is not
sandboxed.** It can do whatever your account can. Add only servers you trust.

### Outcomes

For a tool that is not read-only, a timeout, crash, or error result after the
call was sent is `UNKNOWN`. A failure before it was sent is `FAILED`.

## 5. Build order

Each step is usable, tested, and committed on its own.

| Step | Build | Done when |
| ---- | ----- | --------- |
| 1 | Dashboard | A write can be approved in the browser; injected HTML in a model reply is shown as text |
| 2 | Workflows, with dashboard view | A three-step run survives a daemon kill without repeating a step |
| 3 | MCP client | A real MCP server's tool runs with approval; a changed definition is refused |

Documentation, contracts, and tests are updated with each step.

## 6. Risks and limits

-   Three features in one day means narrow first versions.
-   The dashboard enlarges the attack surface. It needs a security review
    before anyone else relies on it.
-   Starting a process per MCP call is slow for some servers. Reuse can come
    later if measured to matter.
-   Strict `UNKNOWN` handling means some harmless MCP errors will need a
    person to resolve them.

## 7. Open questions

-   Resolved: tested against the official filesystem server 2.4.2.
-   Whether workflow files should also be creatable from the Python SDK
    (proposed: after the first version).
