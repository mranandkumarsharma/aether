# Modules

Where each part of Aether lives. `tests/architecture_test.go` lists what every
package may import and fails if a package imports anything else, so this map
cannot silently go out of date in the direction that matters.

## Direction of dependencies

``` text
cmd/aetherd  (the only place that picks concrete implementations)
    |
    +-- api, ui              delivery over the socket and the web page
    +-- registry             the rules for registering an agent
    +-- scheduler, workflow  decide what runs next
    +-- execution            the agent loop; sees only interfaces
    +-- inference/*          model providers, behind ModelProvider
    +-- tools, tools/*       the Tool Runtime and each kind of tool
    +-- storage/sqlite       implements the storage interfaces
```

Dependencies point towards `agent`, `execution`, and `inference`. Those three
import nothing about HTTP, SQLite, providers, or particular tools.

`cmd/aetherd/tenants.go` gives every account other than the owner a stack of
its own (database, tool runtime, engine, scheduler, workflow runner, API
server, and the sweep that ends approvals left unanswered), started at boot or
on first use; the owner's API server signs each request in and hands it to the
caller's stack (`api.Server.Tenants`). `cmd/aetherd/phone.go` gives the
owner's Telegram bridge what waits and a way to answer it; `expire.go` is the
sweep.

## Packages

| Package (`internal/`) | Responsibility |
|---|---|
| `agent` | Agent definition and its grants |
| `registry` | Every rule an agent passes before it is stored |
| `execution` | Agent loop, state transitions, approvals, recovery; chats (`chat.go`: a session's earlier turns and its own model and notes go into each request); the guard against text from outside (`outside.go`: once a run holds some, calls that are not quiet ask); approvals given by rules and ended when unanswered (`approval.go`, `toolcalls.go`) |
| `scheduler` | Running queued executions with bounded concurrency |
| `attention` | Shows a notification when an approval, a workflow question, or an unknown outcome is waiting for a person (`aetherd -notify`) |
| `workflow` | The workflow engine: definitions, the interpreter, the runner, timers and triggers |
| `rules` | Approval rules: which may be made (never for sending or deleting), and which live rule covers a call |
| `telegram` | The owner's phone: a Telegram bot client, pairing a chat with a code, sending what waits as short lines with Approve and Deny, and taking the taps; knows nothing of the engine |
| `docs` | The text of PDFs (PDFKit through `osascript`) and Word, RTF and OpenDocument files (`textutil`), read in the sandbox with no network |
| `search` | Folders chosen for search: which files are indexed (text files, and documents through the indexer's `Extract`), splitting them into passages, scanning for changes, keyword and meaning queries, through a store it is given |
| `replay` | Test cases from finished runs, and replaying them with the recorded answers and tool results, in a database it is given (the daemon passes SQLite) |
| `inference` | The provider-neutral model contract |
| `inference/groq`, `inference/gemini` | Provider adapters |
| `inference/httpapi` | HTTP rules shared by the adapters |
| `inference/fake`, `inference/inferencetest` | Test provider and contract tests |
| `tools` | Registry, validation, permission, approval, limits |
| `tools/toolkit` | What a tool is |
| `tools/fsguard` | The filesystem boundary every tool goes through |
| `tools/files`, `edit`, `git` | Reading, changing, and history of allowed folders |
| `tools/organize` | Creating folders, moving files, and the Trash |
| `tools/web`, `command`, `skills`, `recall`, `clock`, `notify` | The other built-in tools (`web` has `web_fetch` and `http_request`) |
| `tools/python`, `mcptool` | The user's Python functions and MCP servers |
| `tools/mac` | Reminders, Calendar (add, list, change, delete, free time), Notes, Mail (draft, send), the clipboard, opening links, speech; admins' agents only |
| `tools/mail` | `mail_list` and `mail_read`: the owner's inbox, through `imap`; admins' agents only |
| `imap` | Reads mail from the owner's mail server (Gmail): a small IMAP client with no command that changes anything, and the text of a mail in any form; `imap/imaptest` is a stand-in server for tests |
| `tools/code` | `run_python`: a short program, for a workflow's code step; admins' agents only |
| `sandbox` | The macOS sandbox commands, Python tools, MCP servers, and `run_python` run in |
| `mcp` | MCP client protocol |
| `worker` | One supervised Python process |
| `storage/sqlite` | Persistence, one type per area |
| `memory` | Remembered facts, as a type |
| `api` | HTTP handlers and wire types, one type per feature |
| `ui` | Web page assets and browser sessions, each knowing whose it is |
| `audit` | The audit log, in `audit.db`: sign-ins, changes to accounts and grants, approvals, and every tool call, each entry hashed with the one before it so that `Verify` finds an entry changed or removed later; kept 180 days |
| `accounts` | The people who may sign in: names, roles (admin or member), PBKDF2 password hashes, and what an admin grants a member's agents (`Grants.Allow`), in `accounts.db` |
| `security` | Token, socket, and credential rules |
| `config`, `id`, `text` | Settings and the build's version (`config.Version`), identifiers, safe display of text |

The CLI is `cmd/aether`, split by the thing each command acts on.

## Inside the API

Each feature is its own type, holding only the interface it needs, so code for
one feature cannot reach another's data.

| File (`internal/api/`) | Type | May use |
|---|---|---|
| `agents.go` | `agentAPI` | Reading and removing agents; the registry |
| `executions.go`, `approvals.go`, `stream.go` | `runAPI` | Executions, the engine, the scheduler |
| `chats.go` | `chatAPI` | Chats: turns of one session, with a chat's own model and notes |
| `workflows.go` | `workflowAPI` | Workflows and their runs |
| `connections.go` | `connectionAPI` | MCP servers |
| `maintenance.go` | `maintenanceAPI` | Backups and deleting old runs |
| `users.go` | `userAPI` | Signing in with a password (rate-limited), signing out, who am I, accounts for admins |
| `audit.go` | `auditAPI` | Reading the audit log and checking its chain of hashes, for admins only |
| `members.go` | | What is never a member's (Python tools, MCP, mail triggers), and folder triggers within their grants |
| `rules.go` | `ruleAPI` | Approval rules: list, make or renew, remove |
| `telegram.go` | `phoneAPI` | Pairing the owner's Telegram chat; only the owner's server has a phone |
| `routes.go` | | The route table, who may call what, and `GET /v1/version` |

A new endpoint goes in its feature's `routes()`. The `true` or `false` there
says whether an ordinary dashboard session may call it.

## Inside storage

`sqlite.Store` is `Agents`, `Executions`, `Workflows`, `Memory`, `Servers`,
`Maintenance`, `Search`, `Telegram`, and `Rules` over one connection. A new query goes on the type for its area. Writes that
must happen together use one transaction through the package's helpers, such
as `createExecution` and `transition`.

## Inside the workflow engine

| File (`internal/workflow/`) | Holds |
|---|---|
| `workflow.go`, `kinds.go`, `trigger.go` | Definitions, step types, triggers |
| `check.go`, `template.go`, `condition.go` | Everything checked when a definition is saved, and the templates and conditions |
| `program.go` | The interpreter: pure, no database or clock; where a run is and what it needs next |
| `runner.go` | Reads state, settles what a run waited for, writes one atomic move, fires timers |
| `folder.go`, `hook.go`, `mail.go` | Folder triggers (a new file starts a run), webhook triggers (a call starts one), and mail triggers (a new mail in the inbox starts one) |

Adding a step type means: a constant and a field list (`workflow.go`,
`check.go`), its checks, a case in `program.go`'s `enter`, and, if it needs the
outside world, an action the runner knows how to start. Control steps need
nothing outside the interpreter.

## The web page

`internal/ui/static` is plain browser modules, with no build step.

| Folder | Holds | May import |
|---|---|---|
| `core/` | Building elements, calling the daemon, redrawing | `core` |
| `parts/` | Pieces shared between screens, including the workflow builder: `workflow-model.js` (steps as edited, undo snapshots), `flow-canvas.js` (the flow drawn on the canvas), `node-picker.js` (the + menu and ready-made steps), `step-editor.js` (settings of the selected step and the timers), `icons.js`, `activity.js` (tiles, result strips, the chart by day, side panels) | `core`, `parts` |
| `views/` | One file per screen (`home.js` is the landing screen), and `nav.js` for the sidebar's counts of what needs you | `core`, `parts` |
| `app.js` | Signs in and picks the screen | `core`, `views` |

`internal/ui/ui_test.go` enforces this, and that no script parses text as HTML.

## Adding a tool

1.  Create `internal/tools/<name>` with a package comment.
2.  Export `Tools(...)` returning `[]toolkit.Tool`. A tool that changes
    anything leaves `ReadOnly` false and supplies `Preview`.
3.  Reach the filesystem only through `fsguard.Guard`.
4.  If it needs new settings, add a `toolkit.Need`, validate them in a
    `Prepare` function, and call it from `tools/options.go`. If its settings
    name code that runs, include those folders in `tools.CodeDirs`.
5.  Register it in `tools.New`, and list the package in
    `tests/architecture_test.go`.
6.  Say whether it is `Quiet` (changes nothing and sends nothing off the Mac,
    so it runs without asking even in a run holding text from outside) and
    whether its output is `Outside` text (a mail, a page, another program's
    reply). `internal/tools/outside_test.go` lists both and fails until the
    new tool is placed. A quiet tool with a call that sends something away
    gives `Loud`.
7.  If it sends something away or deletes something, add it to
    `rules.never` and `telegram.pageOnly`: no rule covers it, and the phone
    cannot answer it.

A tool never checks its own approval or output limit; the runtime does that
for all of them.
