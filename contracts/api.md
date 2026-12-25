# Aether local API, v1

HTTP and JSON, on two listeners:

-   **Socket** `$AETHER_HOME/aether.sock` (owner only): every endpoint, with the
    installation token. The CLI and SDK use it.
-   **TCP** `AETHER_ADDR`, loopback: the dashboard. The installation token is
    refused here; only dashboard sessions work.

This describes what is implemented;
planned endpoints are listed in `docs/architecture.md` section 8.

## Authentication

Every endpoint except `GET /v1/health` requires
`Authorization: Bearer <token>`. The daemon creates the token on first start in
`$AETHER_HOME/token`, readable only by its owner.

### Dashboard sessions

`POST /v1/ui/codes` (token only), optionally `{admin: true}`, returns
`{code, url}`, valid once for 60 seconds. An admin session may use every
endpoint except this one, and may not register Python tools. `~/` in paths and
program names without a folder are resolved by the daemon.
`POST /v1/ui/sessions` with `{code}` returns `{session}`, used as
`Authorization: Aether-Session <session>`. A session works only for loopback
`Host` and same `Origin`, and only for reading, starting and cancelling
executions, decisions, and reconciliation. Other endpoints return `403`.

### Accounts and passwords

The people who may sign in are kept in `$AETHER_HOME/accounts.db`, with a role,
`admin` or `member`, and a PBKDF2-HMAC-SHA256 hash of their password (600,000
iterations, a random salt each). The `owner` account, the person whose Mac this
is, always exists, is always an admin, and cannot be disabled or removed; the
token and `aether ui` codes act as the owner.

| Method and path | Who | Body | Success |
| --------------- | --- | ---- | ------- |
| `POST /v1/login` | anyone, from the page | `{name, password, code?}` | `201` `{session, admin, user}`; for an account with two-step sign-in and no `code`, `401` with code `code_required` (only once the password was right); a wrong or used code, `401` `bad_code` |
| `POST /v1/logout` | any session | | `204` |
| `GET /v1/me` | any session | | `200` `{name, role, admin, has_password, two_step, recovery_left?}` |
| `POST /v1/me/two-step` | any session with a password | | `200` `{secret, uri}`: a new TOTP secret (base32) and its `otpauth://` address; nothing changes yet |
| `POST /v1/me/two-step/enable` | any session | `{code}`, from the app | `200` `{recovery_codes}`, ten, shown once; `400` `bad_code` |
| `POST /v1/me/two-step/disable` | any session | `{password}` | `204`; `403` for a wrong password |
| `POST /v1/me/password` | any session | `{current, new}`; `current` may be empty when there is no password yet, but then an admin's account needs an admin session (`403`) | `200` a new `{session, admin, user}`; every other session of the account ends |
| `GET /v1/users` | admin | | `200` `{users}` |
| `POST /v1/users` | admin | `{name, password, role}` | `201` the account |
| `PATCH /v1/users/{name}` | admin | `{role?, disabled?, password?, two_step?}` (`two_step` only `false`: turns it off for someone who lost their phone); all of it is checked before any of it is changed | `200` the account; its sessions end |
| `DELETE /v1/users/{name}` | admin | | `204`; its sessions end |

-   A name is 2 to 32 lower-case letters, digits, `-` or `_`, starting with a
    letter; a password is at least 12 characters.
-   A wrong name, a wrong password, a disabled account, and one with no
    password all get the same `401` "wrong name or password", in about the
    same time. After 5 wrong passwords for a name or from an address, each
    further try waits 30 s, doubling up to 15 minutes (`429` with
    `Retry-After`); a success clears the count.
-   Signing in works only from the page: a loopback `Host` with the same
    `Origin`, or, when `AETHER_PUBLIC_URL` is set, that address (as `Host`, or
    as the `Origin` of a request a proxy on this Mac passed on under the
    loopback name). Behind such a proxy, guesses are counted per
    `Tailscale-User-Login`, else per the last `X-Forwarded-For` address.

### Each account's own data

The owner's data is `$AETHER_HOME/aether.db`. Every other account has its own
database, `$AETHER_HOME/users/NAME/aether.db`, with its own runs, workflows,
timers, folder watches, and MCP servers, and its own workers, which run whether
or not anyone is signed in. A session reaches only its own account's data: the
same routes, answered from that account's database. A disabled account's
workers stop; a removed account's data is moved to `users/.removed/NAME-TIME`,
so that a new account of the same name starts empty. An account's webhooks
are `POST /v1/hooks/{account}/{workflow}/{trigger}`; the owner's keep the
short form.

A member (not an admin) may not use the routes that act on the whole Mac:
accounts, MCP servers, backups, and sign-in codes (`403`).

### Across accounts

Two routes reach another account's data, for a signed-in session.

-   `/v1/accounts/{account}/...`, for admins only, serves these routes from that
    account: `GET /v1/workflows`, `PUT /v1/workflows`,
    `DELETE /v1/workflows/{id}`, `GET /v1/workflows/{id}/timers`,
    `GET /v1/workflows/{id}/versions`, `GET /v1/workflow-runs`,
    `GET /v1/workflow-runs/{id}`, `GET /v1/workflow-nodes`, `GET /v1/agents`,
    and the run's `decision` and `answer`. Anything else is `403`. A saved or
    removed workflow is recorded in the audit log as `workflow_changed` or
    `workflow_removed`, in that account, with the admin as actor.
-   `GET /v1/asked` lists what other accounts' runs ask the caller:
    `{"questions": [{"account", "run_id", "workflow", "step", "type", "prompt",
    "options", "approver", "since"}]}`. That is approval and ask steps that name
    the caller (`approver`), and, for an admin, steps that name no one. It shows
    only the question. The caller answers with
    `POST /v1/asked/{account}/workflow-runs/{id}/decision` or `/answer`, the same
    bodies as for the caller's own runs; nothing else is served there. The
    answer is the run for an admin, and only its `id` and `state` for anyone
    else.

Who may answer a step, on any route: a step with an `approver` is answered by
that account or by the run's own account; a step without one is answered by the
run's own account or by any admin. Anyone else gets `403`. Every decision and
answer is recorded in the audit log (`approved`, `denied`, `answered`) under
the run's account, with who gave it.

### What a member's agents may reach

Every agent acts with this Mac account's permissions, so a member's agents
reach only what an admin granted. `PUT /v1/users/{name}/grants` (admin) takes
`{read, write, hosts, commands, notify}`:

| Grant | Lets the member's agents |
| ----- | ------------------------ |
| `read` | read these folders and anything inside them, and watch them with folder triggers |
| `write` | also change these folders, with approval |
| `hosts` | read and send to these web sites (exact names, such as `example.com`) |
| `commands` | run exactly these `{name, argv}`, with approval, in a granted folder |
| `notify` | show notifications on this Mac |

Folders are full paths (`~/` is expanded), compared after following links, so
a link inside a granted folder grants nothing outside it. Python tools and
MCP servers are never a member's. The grants are checked when an agent is
saved (`400` naming what was not allowed) and before every tool call, so
taking a grant away stops agents made before at their next step; a folder
trigger outside the grants is refused when saved (`403`) and stops watching.
Admins' agents are not limited by grants. `GET /v1/me` includes the caller's
`grants`.

### Audit log

Aether records who did what in `~/.aether/audit.db`, kept for 180 days:
signing in (and wrong passwords, and refusals after too many), signing out,
password changes, accounts added, changed and removed, grants changed,
approvals given or refused, and every tool call an agent made (ran, failed, or
refused by a rule). Each entry has `id`, `at`, `account` (whose account it is
about), `actor` (an account, `agent NAME`, or empty when unknown), `action`,
`detail`, and `from` (the client's address). A tool call's arguments are not
recorded.

-   `GET /v1/audit?action=&account=&before=&limit=` (admins only): entries,
    newest first, at most 200 a page; `before` in the reply asks for the
    next, older page. The reply lists every `actions` value.
-   `GET /v1/audit/verify` (admins): walks the chain. Each entry's hash covers
    its contents and the hash before it, so an entry changed or removed later
    is found: `{"intact": false, "broken": ID}`. The chain shows edits to the
    file; it cannot stop someone who can write the file from rewriting every
    later entry.

## MCP servers

All token only.

| Method and path | Body | Success |
| --------------- | ---- | ------- |
| `PUT /v1/mcp/servers` | `{name, argv, secrets?, read_only?}` | `200` |
| `GET /v1/mcp/servers` | | `200` `{servers}` |
| `DELETE /v1/mcp/servers/{name}` | | `200` |
| `GET /v1/mcp/servers/{name}/tools` | | `200` `{tools}`; starts the server |

`argv[0]` is an absolute path; `secrets` maps environment variables to Keychain
items. Agents take `mcp_tools: ["server/tool"]`; the model sees `server__tool`.
Creating such an agent starts the server.

## Workflows

| Method and path | Body | Success |
| --------------- | ---- | ------- |
| `GET /v1/workflow-nodes` | | `200` `{nodes}`: `type`, `category`, `name`, `description` |
| `PUT /v1/workflows` (token only) | `{name, steps, triggers?}` | `200` Workflow |
| `GET /v1/workflows` | | `200` `{workflows}` |
| `POST /v1/workflows/{id}/runs` | `{input}` | `202` Run |
| `GET /v1/workflow-runs` | query `summary=true`, `workflow=NAME` (the runs of every version of one workflow), `q` (runs whose input, workflow name, or any step's prompt or output has the words), `limit` (at most 5000), or `waiting=true` (every run whose `state` is `WAITING_FOR_APPROVAL`, oldest first, however many came after it) | `200` `{runs}`, newest first, 50 unless `limit` |
| `GET /v1/workflow-runs/{id}` | | `200` Run with steps |
| `POST /v1/workflow-runs/{id}/cancel` | | `200` Run |
| `GET /v1/workflow-runs/{id}` steps add `started_at`, `finished_at` | | when each step's record was made and first written done or failed (absent for steps from before) |
| `GET /v1/workflow-runs`, and `/{id}`, add `needs` | | `WAITING_FOR_APPROVAL` or `RECOVERY_REQUIRED` while the run's `state` is `RUNNING` but one of its steps, or of a run it started, waits for a person |
| `GET /v1/workflow-runs/{id}` adds `queued: true` | | while the run waits its turn behind an earlier run of a one-at-a-time workflow |
| `POST /v1/workflow-runs/{id}/retry` | | `200` Run: a failed run goes on from the step it failed at (the steps before are not run again; the failed try stays in its history); `409` for a run that is not failed, or did not fail at one of its steps |
| `POST /v1/workflow-runs/{id}/decision` | `{step, decision}` (an approval step) | `200` Run |
| `POST /v1/workflow-runs/{id}/answer` | `{step, answer}` (an ask step; one of its options if it has any) | `200` Run |
| `POST /v1/workflows/{id}/hooks/{trigger}/secret` (token or admin session) | | `201` `{secret, url, header}` |
| `POST /v1/hooks/{workflow}/{trigger}` (the webhook's secret, no token) | the run's input, any text up to 256 KiB | `202` `{run_id}` |

A step is `{id, type, ...}`. Its fields depend on its type, and a field its type
does not use is refused. Any step may have `on_error`, a list of steps.

| `type` | Fields |
| ------ | ------ |
| `agent` | `agent`, `input` |
| `tool` | `agent`, `tool`, `arguments` (an object; text values may hold placeholders) |
| `approval` | `message` |
| `ask` | `message`, `options` (none, or 2 to 10 answers), `name` (the variable that keeps the answer) |
| `set_variable` | `name`, `value`, `value_type` (`text`, `number`, `boolean`, `json`) |
| `if_else` | `condition`, `then`, `else` |
| `switch` | `value`, `cases` (a list of `{"match": text, "steps": [...]}`), `else`, `ignore_case` |
| `for_each` | `items`, `format` (`lines` or `json`), `as`, `max_items`, `body` |
| `while` | `condition`, `max_iterations` (1 to 100), `body` |
| `fail` | `message` |
| `stop` | |
| `sleep_for` | `duration`, such as `30m` |
| `sleep_until` | `until`, a time in RFC 3339 |

A `condition` is `{all: [...]}` or `{any: [...]}` of `{left, op, right?,
ignore_case?}`. `op` is `equals`, `not_equals`, `contains`, `not_contains`,
`starts_with`, `ends_with`, `greater_than`, `less_than`, `is_empty`, or
`is_not_empty`. Text fields may use `{{input}}`, `{{steps.ID.output}}`, and
`{{vars.NAME}}`; the whole design is in `docs/design-workflows.md`.

An agent or tool step may have `retry`, `{max, wait?}`: `max` is 1 to 5 more
tries and `wait` a pause of `1s` to `1h` (10s if absent). A try is repeated only
if it changed nothing; see `docs/design-workflows.md`. A step waiting to try
again is `SLEEPING` with `wake_at` and the reason in `error`.

`POST /v1/workflow-test` with `{step, sample: {input?, outputs?, vars?}}` runs one
agent or tool step alone: it fills in the step's text from the sample, starts an
execution (the agent given that text, or one call of its tool with no model), and
returns it, `202`. Permissions and approvals are the agent's. Anything else, an
unknown agent or tool, or a value the sample lacks, is `400`.

`GET /v1/workflows/{id}/versions` returns `{workflows: [...]}`, every version of
that workflow, the newest first, each as in `GET /v1/workflows`. The ID of any
version finds them all.

A run records the version it follows: each run has `version`, and, when a
trigger started it, `trigger` (its ID) and `trigger_spec` (that trigger as
the run's version defined it). A run started by hand has neither.

`GET /v1/workflows/{id}/timers` returns every trigger, `{timers: [{id, type,
every?, cron?, zone?, folder?, pattern?, from?, subject?, url?, secret_at?, enabled, next_at?,
events: [{at, outcome, run_id?, detail?}]}]}`, the newest event first, at most 20
of each. `outcome` is `STARTED`, `SKIPPED` (the last run was still going),
`FAILED` (`detail` says why), `REFUSED` (a webhook call turned away: no or wrong
secret, or switched off), or `WATCHING` (a folder or mail trigger began watching,
or could not look). `next_at` is present once an enabled timer has been seen running. A
webhook has `url`, and `secret_at` once it has a secret; the secret itself is
never shown again.

A workflow may have `limits`, `{max_minutes?, max_tokens?, one_at_a_time?}`, with 0 or absent for
no limit: a run still going after `max_minutes` (up to 10080), or whose own steps
have used `max_tokens` (1000 to 10000000), is failed with a reason that names the
limit, and what it started is cancelled.

A workflow may declare `params`, up to 16 variable names. A `workflow` step may
have `with`, `{name: text}` giving those params (the text may use placeholders),
and `returns`, a list of the child's variables to copy back as variables of the
caller; a param not given is an empty text.

A `workflow` step is `{id, type: "workflow", workflow, input, with?, returns?}`: it makes a run of
the newest version of the workflow named `workflow`, which must exist when it is
saved, and waits. Its answer is the child's last agent, tool, or workflow
answer. The child run has `parent_run_id`; the step has `child_run_id`, and
`child_state` while the child is going. Runs nest 3 deep, and cancelling a run
cancels those it started.

A trigger is `{id, type: "timer", every | cron, zone?, input?, enabled?}`. Give
`every`, from `1m` to `168h`, or `cron`, five fields (minute, hour, day of the
month, month, day of the week) such as `0 9 * * MON-FRI`, with `zone`, a time
zone name such as `Europe/London`, or the Mac's own zone if absent. Nothing
fires until `enabled` is true.

A webhook is `{id, type: "webhook", input?, enabled?}`. Make its secret with
`POST /v1/workflows/{id}/hooks/{trigger}/secret`, which shows it once and stops
any older one working; only its SHA-256 hash is kept. A program then sends
`POST /v1/hooks/{workflow name}/{trigger id}` to the daemon's address with the
secret in `X-Aether-Secret`; the body, if not empty, is the run's input, else
`input`, else `webhook call`. The call is refused with `403` if its `Host` is not
a loopback IP such as `127.0.0.1` (use the `url` given, not `localhost`) or it carries an `Origin` (a web page), `401` without the right
secret, `409` while it is switched off, `413` over 256 KiB, `400` if not text, and
`429` with `Retry-After` while the last run it started is still going.

A timer may add `missed: "skip"`: a time missed while Aether was not running
is skipped, rather than run once late (the default).

An after trigger is `{id, type: "after", workflow, on?, enabled?}`: when a run of
`workflow` ends (`on`: `done`, the default, `failed`, or `ended`), a run of this
workflow starts with that run's last answer as its input (or, with no answer,
a line saying so), in the same
transaction. A chain of such runs stops at depth 3. `{{now}}` in any template is
the date and time the step starts, such as `2026-12-22 09:30 Tuesday`.

A folder trigger is `{id, type: "folder", folder, pattern?, enabled?}`. `folder`
is a full path (one starting `~/` is taken from the home folder when saved), which need not exist yet; `pattern`, such as `*.pdf`, matches
names ignoring capitals. About every 5 seconds it starts a run for each new file,
with the file's full path as the input, at most 5 at a look. Folders, links,
hidden files, and partial downloads (`.crdownload`, `.download`, `.part`,
`.partial`, `.tmp`) are skipped, and a file must have been unchanged for 2
seconds. Files there when it is first switched on, or when its folder or pattern
changes, are left alone; a file that is removed and comes back is new again; files
that arrive while the daemon is off are picked up when it starts. A folder of more
than 5000 entries is not watched.

A mail trigger is `{id, type: "mail", from?, subject?, every?, enabled?}`, for
admins only. Every `every` (from `1m` to `1h`, `5m` if empty) it reads the last
two days of the inbox, at most 30 mails, whose sender has the words of `from`
and subject those of `subject`, and starts a run for each mail it has not seen, the
oldest first, at most 5 at a look. The input is `New mail #<number> from
<sender>: <subject> (<received>)`; `mail_read` with the number gives the text.
Mail there when it is first switched on, or when `from`, `subject` or `every`
changes, is left alone. A mail is claimed before its run is made, so a crash may
lose a run but never repeat one. A run it starts holds text from outside: its
agent steps' calls that are not quiet ask first. A member's mail trigger is
refused with 403.

A changed definition, triggers included, is stored as a new version with a new
`id`. Run states: `RUNNING`, `WAITING_FOR_APPROVAL`, `COMPLETED`, `FAILED`,
`CANCELLED`. A run lists its steps as records, one for each pass of a step, in
order, each with `position`, `id`, `type`, `state`, `block` (where in the
definition, such as `each[2] › route then`), `error`, `wake_at` for a sleeping
step, and `execution_state` while its execution is unfinished. Its `variables`
are shown as JSON text, shortened. A run started by a timer has `trigger`, the
trigger's id; it is absent for a run started by hand. A step's state is `RUNNING`,
`WAITING_FOR_APPROVAL`, `SLEEPING`, `DONE`, or `FAILED`.

## Endpoints

| Method and path                      | Request body                      | Success             |
| ------------------------------------ | --------------------------------- | ------------------- |
| `GET /v1/health`                     |                                   | `200` `{"status"}`  |
| `GET /v1/search/sources`             |                                   | `200` `{sources: [{id, folder, embedder?, created_at, scanned_at?, files, passages, embedded, skipped, failed, problem?}]}` |
| `POST /v1/search/sources`            | `{folder, embedder?}`, a full path to a folder; `embedder` such as `local:nomic-embed-text` also searches it by meaning | `201` Source, and a scan begins; `409` if it is searched already; `403` for a member outside their granted folders, or choosing a cloud model (`gemini:`); `400` for a model that cannot make vectors |
| `PATCH /v1/search/sources/{id}`      | `{embedder}`, `""` for words only  | `200` Source; its old vectors are dropped (the cache keeps them); recorded in the audit log as `search_model_changed` |
| `DELETE /v1/search/sources/{id}`     |                                   | `200`; its files and passages are forgotten. A folder inside another that is also searched keeps its own files and model; once removed, the outer folder takes them over |
| `POST /v1/search/scan`               |                                   | `202`; every folder is scanned now |
| `POST /v1/search`                    | `{query, folder?, since?, limit?, mode?}` (`mode` `words` or `meaning` to search one way only) (`since` a date such as 2026-11-01; `limit` 1 to 10, default 5) | `200` `{hits: [{path, start_line, end_line, start_byte, heading?, text, modified, score, found}], note?}`: by words, and by meaning where a folder has a model, joined by Reciprocal Rank Fusion; `found` is `words`, `meaning` or `both`; `note` says when a model did not answer and words alone were used; at most two passages a file, 8,000 bytes in all; `400` for a query with no words |
| `GET /v1/executions/{id}/case`       |                                   | `200` a test case: `{version, made, agent, input, tools, turns: [{response, calls}], result}`; `409` if the run has not ended |
| `POST /v1/replay`                    | `{case, model?}`                  | `200` `{same, differences, result, calls, answers, took}`: the case replayed with its recorded answers and tool results in a database of its own, or with `model` given the same task (tools still return recorded results; a call not in the case is refused). Nothing is run. |
| `POST /v1/agents`                    | `{name, model, instructions?, tools?, allowed_paths?, write_paths?, python_tools?}` | `201` Agent |
| `PUT /v1/agents`                     | same                              | `200` unchanged, or `201` new version |
| `POST /v1/backups`                   | `{path}`, absolute and not yet a file | `201` `{path}` |
| `POST /v1/history/delete`            | `{older_than_days, dry_run?}`     | `200` `{executions, workflow_runs}`; kept are a workflow run started by one that is kept, and every turn of a chat with a turn that is kept |
| `GET /v1/executions`                 | query `summary=true` (optional); `scope=direct` lists only runs started on their own (neither a chat's turn nor a workflow step), up to 200; with it, `q` keeps those whose task, answer, or agent name has the words; `agent=ID` lists the runs of every version of an agent; `waiting=true` lists every run that waits for a person (`WAITING_FOR_APPROVAL` or `RECOVERY_REQUIRED`), oldest first, however many came after it; `limit` (at most 5000) | `200` `{executions}`, newest 50 unless `limit`; each has `source` `{kind: chat\|workflow, id, name}` when it was a chat's turn or a workflow run's step |
| `GET /v1/agents/{id}/memories`       |                                   | `200` `{memories}`  |
| `DELETE /v1/memories/{id}`           |                                   | `200`               |
| `GET /v1/agents`                     |                                   | `200` `{agents}`    |
| `GET /v1/agents/{id}`                |                                   | `200` Agent         |
| `GET /v1/agents/{id}/versions`       |                                   | `200` `{agents}`, every version of the agent, newest first, from the ID of any one |
| `POST /v1/agents/{id}/executions`    | `{input}`                         | `202` Execution     |
| `GET /v1/executions/{id}`            |                                   | `200` Execution     |
| `GET /v1/executions/{id}/partial`    |                                   | `200` `{state, text}`, the answer so far |
| `POST /v1/executions/{id}/cancel`    |                                   | `200` Execution     |
| `GET /v1/executions/{id}/events`     | query `after=<sequence>`          | `200` `{events}`    |
| `GET /v1/executions/{id}/tool-invocations` |                             | `200` `{tool_invocations}` |
| `GET /v1/executions/{id}/approvals`  |                                   | `200` `{approvals}` |
| `POST /v1/approvals/{id}/decision`   | `{decision: "approve" \| "deny"}` | `200` Approval      |

An approval still pending after `aetherd -approval-expiry` (1 hour by
default; 0 for ever) is denied by the daemon, as if the person had said no,
and recorded in the audit log; a decision after that gives `409`.
| `POST /v1/tool-invocations/{id}/reconcile` | `{outcome: "succeeded" \| "failed"}` | `200` Tool invocation |

-   `name` is 1-64 letters, digits, `-` or `_`, and unique.
-   `model` is `provider:model`. Providers: `groq`, `gemini`, `fake`.
-   `tools` may contain `list_files`, `read_file`, and `search_files`, which
    require `allowed_paths`, and `write_file`, which requires `write_paths`.
    Each list holds up to 10 absolute, non-hidden directories, none containing
    Aether's data directory. A folder name may only refer to one directory.
-   A decision applies once. Deciding a settled approval, or reconciling an
    invocation that is not `UNKNOWN`, returns `409`. Neither endpoint runs a
    tool directly; the execution is queued to continue.
-   Each of `python_tools` is `{name, description, parameters, read_only,
    timeout_seconds, python, sdk_path, module}`; a parameter is `{name, type,
    description?, required}` with type `string`, `integer`, `number`, or
    `boolean`. Paths are absolute. The daemon adds `module_hash` and lists the
    tool in `tools`.
-   Further built-in tools: `edit_file` (needs `write_paths`), `git_log` and
    `git_show` (`allowed_paths`), `recall`, `remember`, `web_fetch`
    (`allowed_hosts`), `recall_runs`, `run_command` (`commands` as `[{name, argv}]` and
    `command_dir`), and `load_skill` (`skills_dir`). `argv[0]` is an absolute
    path. A setting no tool uses is rejected.
-   `PUT` replaces nothing: a changed definition is a new agent with a new
    `id` and the next `version`. Earlier executions keep theirs.
-   With `summary=true`, a list keeps only the first 200 characters of each
    `input` and `error`, and executions leave out `output`. Fetch one record for
    the rest.
-   `partial` gives the text of an answer while the model is still writing it.
    It is for showing progress only: it is not saved, may start again if the
    request is retried, and is empty at all other times.
-   At most 100 executions may be queued; further ones get `429 queue_full`.
-   Request bodies are limited to 1 MiB. Unknown fields are rejected.
-   Lists take `limit`, a positive number, at most 5000 (`400` otherwise):
    `GET /v1/chats` (200 unless given), `GET /v1/executions` (50; 200 with
    `scope=direct`), `GET /v1/workflow-runs` (50). A list that comes back
    full may have more; ask again with a larger `limit`.
-   An events page holds at most 500 events. Repeat with `after` set to the last
    sequence received until the page is empty.
-   Cancelling a cancelled execution succeeds. Cancelling a completed or failed
    one returns `409`.

## Rules

Rules let routine calls run without asking (installation token or a
signed-in account; not the page's plain sessions).

| Method and path | Body | Result |
|---|---|---|
| `GET /v1/rules` | | `200` `{rules: [{id, tool, agent?, host?, created_at, until, uses, last_used?}]}` |
| `POST /v1/rules` | `{tool, agent?, host?}` | `200` the rule; `400` if none may be made |
| `DELETE /v1/rules/{id}` | | `200` `{status: "removed"}`; `404` |

A rule allows one of Aether's own tools, for one agent (by name) or any, and
for `web_fetch` and `open_link` one site (exact, `www.` ignored), for 30 days;
posting the same tool, agent and site again renews it. No rule may be made
for `mail_send`, `calendar_delete`, `trash_file`, `run_command`,
`http_request`, MCP tools or agents' Python tools. A call a rule covers is
approved at once, recorded as an approval whose summary begins "Allowed by
your rule", and its `approval.granted` event carries `rule_id`; it is not used
for an agent's call in an execution that holds text from outside (a
workflow's tool step may use it). A pending approval from
`GET /v1/executions/{id}/approvals` carries `rule`, `{tool, agent, host?}`,
when a rule may be made for such calls. Making and removing a rule is in the
audit log (`rule_made`, `rule_removed`).

## Version

`GET /v1/version` gives `{version}`, the daemon's build: a release's version,
or `dev-<commit>` (with `+changes` if files had changed) for a build from
source. `aether version` prints it beside the command line's own, and
`aether doctor` says when they differ, as after a rebuild without a restart.

## Telegram

The owner's phone, through a Telegram bot (installation token only; members
get `403`). The daemon has a bot when it found a token at start
(`AETHER_TELEGRAM_TOKEN`, or the Keychain item `aether-telegram`).

| Method and path | Body | Result |
|---|---|---|
| `GET /v1/telegram` | | `200` `{ready, paired, bot?, hint?}` |
| `POST /v1/telegram/pair` | | `200` `{code, until, bot?, message}`; `409` without a bot |
| `DELETE /v1/telegram` | | `200` `{status: "unpaired"}`; `409` without a bot |

`pair` makes a code of 8 letters and digits, good for 10 minutes and once (a
group that sends it is refused, and uses it up); the
chat that sends it to the bot (`/start CODE`) becomes the only one listened
to, in place of any before. What waits for the owner (an agent's call to
approve, a workflow's approval step or question) is sent once as a short line:
the tool and its target, never a body or contents. A call of `mail_send`,
`calendar_delete`, `trash_file`, `run_command` or `http_request`, of an MCP
server's tool or an agent's Python tool, and a workflow's question, come with
no buttons: they are answered on the page. A tap is checked against the
paired chat, the message it was on, and what still waits, then decided as the
page decides and recorded in the audit log with "(answered in Telegram)".
Messages of things answered elsewhere, or ended unanswered, are edited to say so.

## Chats

A chat is a conversation with one agent. Each message is a turn: an
ordinary execution in the chat's session, with the agent's permissions and
approvals. The model sees the answered turns before it (the newest 20, up to
48 KB). A chat has settings of its own, which leave the agent unchanged:
`model` (`provider:model`, used in place of the agent's) and `notes` (added
to the agent's instructions, at most 4,000 characters).

-   `GET /v1/chats?q=`: chats, the most recently used first, each with
    `turns` (how many messages) and `match` (a piece of the latest message
    that has the words, or of the latest message with no `q`). With `q`,
    only chats whose title or any message has the words. Archived chats are
    left out; `archived=true` lists only them. Each chat has `archived: true`
    when it is.
-   `POST /v1/chats` `{agent_id, message, model?, notes?}`: starts a chat;
    `202` with `{chat, turn}`. Its title is the message's first line. Its model
    is `model`, or the agent's model at that moment; it never changes after.
    `400` for a model Aether cannot use.
-   `GET /v1/chats/{id}`: `{chat, turns}`, turns oldest first.
-   `POST /v1/chats/{id}/messages` `{message}`: the next turn, `202`; `409`
    while the last answer is unfinished. It brings an archived chat back.
-   `PATCH /v1/chats/{id}` `{title?, notes?, archived?}`: changes the title and
    notes for later turns, or archives the chat (`false` brings it back). A
    chat's model is fixed when it starts: `model` other than its own is `409`
    `model_fixed`.
-   `DELETE /v1/chats/{id}`: deletes the chat and every turn, with their
    events, tool calls, and approvals; `200` `{status: "deleted"}`. `409` while
    a turn is unfinished or waiting for a person (stop it or answer it first).
    With `?forget=true` it also deletes what the chat's turns saved with
    `remember`, in the same transaction.
-   `GET /v1/chats/{id}/memories`: `{memories}`, what the chat's turns saved to
    the agent's memory (each `{id, text, created_at}`), oldest first.

Follow a turn with `GET /v1/executions/{id}`, `/partial`, `/tool-invocations`
and `/approvals`, as for any run.

## Models

`GET /v1/models`: `{models: [{id, label, ready, hint?}]}`, the models the page
offers, in order. `ready` is false when the provider has no API key, and
`hint` then says how to add one; neither ever holds a key. A key added to the
Keychain counts at once. An agent may still name any other model of a known
provider through the API or the command line.

## Changes

`GET /v1/changes?since=VERSION` (any session) answers `{version}`, a name for
the state of Aether's data that differs after any write that changed a row, and
after the daemon restarts. With no `since`, or one that differs, it answers at
once; otherwise at the next change, after 20 seconds with the same version, or
when the daemon stops. The page keeps one such request open and redraws only
when the version moves, instead of asking for everything every few seconds.

## Activity

`GET /v1/stats` (any session) counts what Aether has done, in the database:

-   `days`: the last 14 days by the Mac's clock, oldest first, each
    `{date, runs, workflow_runs, tokens}`. `runs` and `workflow_runs` are
    `{done, failed, other}` (other is cancelled, waiting, or still going), by the
    day each began; `tokens` adds up input and output tokens of model answers.
-   `agents` and `workflows`: the last 30 days, busiest first, each with `runs`,
    `done`, `failed`, `other`, `last_at`, and `recent`, the states of its latest
    10 runs, oldest first. Workflows are by name, all versions together; a
    removed one is named `removed`.
-   `waiting`: runs and workflow runs of the last 30 days that wait for a
    person; `active`: those still at work.

At most 20000 runs of each kind are counted.

## Event stream

`GET /v1/executions/{id}/events` with `Accept: text/event-stream` returns
Server-Sent Events. Each frame has `id` (the sequence), `event` (the type) and
`data` (an Event object as JSON). Comment lines are sent while idle.

The stream finishes with `event: end` and `data: {"state": ...}` when the
execution is completed, failed, cancelled, or needs recovery. A stream that
closes without it was interrupted: reconnect with `Last-Event-ID` (or `after`).
At most 20 streams may be open; further requests get `429`.

## Objects

**Agent:** `id`, `name`, `version`, `instructions`, `model`, `tools`,
`allowed_paths`, `write_paths`, `python_tools`, `created_at`.

**Approval:** `id`, `execution_id`, `invocation_id`, `tool_name`, `arguments`,
`summary` (the change, written by Aether), `state` (`PENDING`, `APPROVED`,
`DENIED`, `CANCELLED`), `created_at`, `decided_at?`.

**Tool invocation:** `id`, `name`, `version`, `arguments` (the model's raw
text), `state`, `output?`, `error?`, `observation?` (for `UNKNOWN` only),
`created_at`, `updated_at`. States are
listed in `docs/architecture.md` section 6.5.

**Execution:** `id`, `agent_id`, `agent_version`, `session_id`, `state`,
`input`, `output?`, `error?`, `created_at`, `updated_at`, `started_at?`.

States are listed in `docs/architecture.md` section 7. `COMPLETED`, `FAILED`
and `CANCELLED` are final.

**Event:** `sequence` (starts at 1 per execution), `type`, `schema_version`,
`payload`, `created_at`.

## Event types, schema version 1

| Type                          | Payload                                     |
| ----------------------------- | ------------------------------------------- |
| `execution.created`           | `{}`                                        |
| `execution.queued`            | `{}`                                        |
| `execution.started`           | `{}`                                        |
| `model.requested`             | `{provider, model}`                         |
| `model.responded`             | `{text, tool_calls?, finish_reason, usage}`; each tool call is `{id, name, arguments}` |
| `execution.waiting_for_tool`  | `{}`                                        |
| `execution.tools_completed`   | `{}`                                        |
| `tool.requested`, `tool.authorized`, `tool.started`, `tool.succeeded` | `{invocation_id, name}` |
| `tool.failed`, `tool.denied`, `tool.unknown` | `{invocation_id, name, error}` |
| `tool.reconciled`             | `{invocation_id, name, outcome}`            |
| `approval.requested`          | `{approval_id, invocation_id, name}`        |
| `approval.approved`, `approval.denied` | `{approval_id, invocation_id}`     |
| `execution.completed`         | `{}`                                        |
| `execution.failed`            | `{error}`                                   |
| `execution.cancelled`         | `{}`                                        |
| `execution.recovered`         | `{interrupted_state}`                       |
| `execution.recovery_required` | `{interrupted_state}`                       |

`execution.started` appears again when a recovered execution resumes. Clients
must ignore unknown event types and payload fields.

## Errors

```json
{"error": {"code": "not_found", "message": "execution not found"}}
```

Codes: `invalid_request` (400), `unauthorized` (401), `not_found` (404),
`conflict` (409), `too_large` (413), `too_many_streams` (429),
`queue_full` (429),
`internal` (500).
