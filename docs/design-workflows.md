# Workflow engine design

**Status:** implemented.\
**Date:** 2026-12-12\
**Replaces:** section 3 of `design-v0.3.md`, which described a fixed list of
`agent` and `approval` steps.

## 1. Scope

A workflow is a definition of steps that Aether carries out for you, on this
Mac, while the daemon runs. It can branch, repeat, keep variables, wait, call a
tool, and recover from a failed step.

It is a **bounded** engine, not a general one. It has no code in definitions,
no parallel branches, no graph with arbitrary jumps, no distributed workers,
and no triggers from outside the machine. Those are left out on purpose; see
section 11.

Rules that do not change:

-   A model proposes; Aether authorizes and executes.
-   Anything that changes something needs approval.
-   State is saved before it is relied on, and an uncertain outcome is
    `UNKNOWN`, never repeated.
-   Text from a model or a tool is data. It is never part of a definition.

## 2. Definition

A workflow is a name, a list of steps, and optional triggers. Steps may hold
other steps, so a definition is a tree.

``` json
{
  "name": "triage",
  "triggers": [{"id": "morning", "type": "timer", "every": "24h", "enabled": true}],
  "steps": [
    {"id": "list", "type": "tool", "agent": "files", "tool": "list_files",
     "arguments": {"path": "inbox"}},
    {"id": "each", "type": "for_each", "items": "{{steps.list.output}}", "format": "lines",
     "body": [
       {"id": "judge", "type": "agent", "agent": "reader", "input": "Is this urgent? {{vars.item}}"},
       {"id": "route", "type": "if_else",
        "condition": {"all": [{"left": "{{steps.judge.output}}", "op": "contains", "right": "yes", "ignore_case": true}]},
        "then": [{"id": "ask", "type": "approval", "message": "Escalate {{vars.item}}?"}]}
     ],
     "on_error": [{"id": "note", "type": "fail", "message": "stopped at {{vars.item}}: {{vars.error}}"}]}
  ]
}
```

### Step types

| Category | Type | What it does |
|---|---|---|
| Trigger | `manual` | Start by hand, from the page, command line, or API. Every workflow has it. |
| Trigger | `timer` | Start every so often. Off until switched on. |
| Action | `agent` | Run an agent. Its answer is `{{steps.ID.output}}`. |
| Action | `tool` | Run one tool of an agent, with no model. The result is `{{steps.ID.output}}`. |
| Action | `workflow` | Run another workflow, by name, with an `input`, and wait. See below. |
| Action | `parallel` | Start a run of each of `branches` (2 to 10, each `{workflow, input}`) at once, as child runs, and wait for all. The output is their answers as a JSON list, in branch order. If one fails or is cancelled, the others are stopped and the step fails. The step keeps one record, whose `child_run_id` lists the runs separated by commas; so a run still has one open step, and recovery is as for a workflow step. |
| Action | `tool` with `run_python` | A code step: a short Python 3 program, given `input` on stdin; its answer is what it prints. Sandboxed with no network, no file changes (a throwaway folder only), and no reading in the home folder outside its agent's read folders; 30 s at most, 64 KiB of output. Only admins' agents may have the tool. |
| Action | `classify` | An `agent` puts `input` into one of `options` (2 to 50 kinds). The answer, trimmed and matched ignoring capitals, quotes and a full stop, is the step's output and, if `name` is given, `{{vars.NAME}}`; any other answer fails the step. The text is fenced and the agent told not to follow it. |
| Action | `extract` | An `agent` takes `fields` (1 to 20 names) out of `input`. It answers with a JSON object (the first `{` to the last `}`); each field becomes `{{vars.FIELD}}` as text, empty if missing; the output is those fields as JSON. No object fails the step. |
| Control | `pick` | Take one value out of the JSON in `value` by `path` (names and list positions joined by dots, such as `items.0.name`), kept as the variable `name`. Nothing there fails the step. |
| Control | `split` / `join` | Make a list of the text in `value` (split at `separator`, one per line if empty; blanks dropped), or text of the JSON list in `value` (joined with `separator`, a new line if empty), as the variable `name`. |
| Control | `append` | Add `value` to the list variable `name`, making it if need be: in a loop, it gathers each pass's answer. |
| Control | `together` | Runs its lanes at the same time inside the run. `body` holds 2 to 8 `lane` steps, and each lane's `body` holds its steps. Each lane has its own cursor in the run's state (`State.Lanes`: stack, open record, retries), and one Advance moves every lane that can move, so both lanes' first steps start in the same transaction. A lane sees what came before the step, not what the lanes beside it make; steps after see all of it. A lane holds no approval, ask, wait_url, stop or other together step, and break/continue do not reach out of it. When a lane fails with no handler inside it, the others start nothing more, and the step fails, once each lane's step under way is done, with the first lane's reason; `on_error` on the step can catch it. Run again restarts the whole step. |
| Blocking | `wait_url` | Watch an https page with `agent`'s web permission (its allowed sites, public addresses, text only; a member's grants checked at every look). The run first waits for one approval that states the address, `every` (1m–24h, default 5m), how long (`duration`, up to 168h, default 24h) and `value` if any; then the runner looks in the background, without asking again, until the page changes (or shows `value`). The output is the page's text; no change in time fails the step. The owner agreed on 2026-12-22 to this one approval for a bounded watch, against "every web read is approved". |
| Blocking | `wait_file` | Sleep until a file is at `path` (a full path, or `~/`), looking every 3 s, for at most `duration` (1m to 168h; 1h if empty); the output is the path. No file in time fails the step. For a member, the folder must be one they may watch. |
| Any action | `undo` block | On an agent, tool or workflow step: if the run later fails with no handler, the undo blocks of the steps that finished run, the latest first, then the run ends failed with its first reason (an undo step failing too is added to it). Inside a loop, a step's undo runs once per pass. The step's own `on_error` does not catch its undo, a lane that fails after a step with undo fails the run like any other step, and a run that has been undone cannot be run again from its failed step. |
| Control | `break` / `continue` | Only inside a `for_each` or `while` body (refused elsewhere when saved): leave the innermost loop and go on after it, or end this pass and go on with the next. |
| Control | `set_variable` | Keep a value as `{{vars.NAME}}`. Text, number, boolean, or JSON. |
| Control | `if_else` | Run the `then` or the `else` steps. |
| Control | `switch` | Compare `value` (after placeholders, ignoring spaces at the ends, and capitals if `ignore_case`) with each case's `match`; run the steps of the first that is equal, or `else`. At most 20 cases; a case with no steps does nothing. |
| Control | `for_each` | Run `body` for each item of a list. |
| Control | `while` | Run `body` while a condition holds, up to `max_iterations` (at most 100). |
| Control | `fail` | Stop with a message. |
| Control | `stop` | End the run successfully. |
| Blocking | `approval` | Wait for a person, for at most `duration` if given (then it counts as denied). `approver`, an account's name (checked when saved), says who answers: that person, in their own Needs you, seeing only the question, or the run's own account. With no `approver`, the run's account or any admin answers. `ask` takes `approver` too. The output is `approved` or `denied`. Denied: the steps in `else` ("If denied") run and the run goes on; with none, an enclosing `on_error` handler takes over, else the run is cancelled. |
| Blocking | `ask` | Wait until a person answers `message`, choosing one of `options` (2 to 10) or, without them, in their own words. The answer is kept as the variable `name` and is the step's output. Answer with `POST /v1/workflow-runs/{id}/answer`. With `duration`, it waits at most that long, then takes `value` as the answer if given, or fails. |
| Blocking | `sleep_for`, `sleep_until` | Wait for a time, up to 7 days. |

Any step may have `on_error`, a list of steps that run if it fails, or if
anything inside it fails and has no handler nearer. The variables `error` and
`error_step` describe the failure, and the run carries on after the step. A
handler that fails catches nothing more, so failures cannot go round in a
circle. A denied approval is a failure, caught the same way; with no handler,
it cancels the run as before.

### Templates, variables, conditions

Text fields may hold `{{input}}`, `{{steps.ID.output}}` (an agent or tool step),
and `{{vars.NAME}}`. A variable holds JSON, and `{{vars.person.name}}` or
`{{vars.list.0}}` reads into it. `for_each` sets `item` and `item_index`, or
the name given by `as` and that name plus `_index`.

Text that is substituted is never expanded again, so a model that writes
`{{vars.secret}}` gets that text, not the variable.

There is **no expression language.** A condition is a list of comparisons, all
or any of which must hold: `equals`, `not_equals`, `contains`, `not_contains`,
`starts_with`, `ends_with`, `greater_than`, `less_than` (numbers), `is_empty`,
`is_not_empty`, each optionally ignoring case. Text from a model can be
compared but cannot add logic.

A tool's `arguments` are a JSON object whose **string values** are templates.
The engine fills them in and then builds the JSON, so substituted text can
change a value but never add, remove, or rename an argument.

A definition is checked when it is saved: types and fields, unique ids, that
every placeholder names something set earlier, that agents exist and have the
tool, and every limit below. Something set inside an earlier branch counts as
set; whether it was set on this run is only known while running, and reading an
unset variable fails the step with a message that names it.

## 3. How a run is carried out

A run keeps, in the database:

-   **State** (JSON on the run): the variables, which block it is in and at
    which step (a stack of blocks), loop positions, and a counter.
-   **Step records**, one per pass of a step that waits or has an effect. A step
    in a loop has a record for each pass, labelled such as `each[2] › route then`.
-   A **version** that rises with every change.

Control steps (`set_variable`, `if_else`, `switch`, the loops, `fail`, `stop`) run inside
the engine and touch nothing outside it. The runner works through them in
memory until it reaches a step that needs the world (an agent, a tool, an
approval, a sleep), and then writes, in **one transaction**: the new state, the
step record, and the execution if one starts. The write applies only if the run
still has the version it was worked out from.

That gives the properties the rest of Aether relies on:

-   A crash before the write leaves the old state, which gives the same result
    again, so nothing is lost or repeated. A test restarts a run from saved state
    at every wait and checks that it does exactly what it would have done.
-   Two runners, or a runner and a cancel or an approval, cannot both move a
    run. One loses and does nothing.
-   A step cannot start twice.

A step that waits is settled on a later look: an execution that finished, a
sleep whose time has come, or a person's answer, which is recorded by the API
and picked up by the runner.

### Which runs the runner looks at

The runner reads a run only when something may have moved it on. Each run has
a **due time** (`due_at`):

-   **1 means now.** Whatever can move a run on sets it to 1 in its own
    transaction: an execution the run waits on ending (inside the execution's
    transition), a child run ending (its parent), a run ending (the runs of
    the same workflow waiting their turn behind it), and a person answering,
    deciding or running it again.
-   **A time** means the earliest wake of one of its steps: a sleep, a file or
    page wait's next look, a wait limit, a retry's pause, a time limit.
-   **0** means not until one of those happens.

A pass reads only the runs that are due (an indexed query, at most 500). After
each visit it sets the run's next due time from its steps. That update applies
only if nothing poked the run in the meantime (a `poked` counter, checked like
the version), so a wake-up that arrives during a visit is never lost.

The scheduler wakes the runner as soon as an execution stops, so the next step
starts at once rather than at the next half-second tick. Once a minute the
runner still reads every active run, as a safety net and to notice token limits
while a run waits on a long execution. Definitions are compiled once per
version and kept.

Measured with `TestLoad` (the real runner, scheduler and database, with runs
blocked inside an agent step waiting for an approval, and three-step runs that
must finish):

| Waiting / finishing | Before: all done, runs read a step | After |
|---|---|---|
| 200 / 50 | 1.33 s, 7.0 | 174 ms, 1.3 |
| 1,000 / 50 | 1.36 s, 34.9 | 210 ms, 1.3 |
| 3,000 / 100 | 1.25 s, 50.9 | 632 ms, 1.3 |

Before, every change anywhere led to reading every active run, so the work grew
with the number of waiting runs. Now it is about one read per step, whatever
else is waiting. The test fails above two reads a step.

### Failure and recovery

| Stopped while | Result |
|---|---|
| Between steps | The next look carries on. |
| An agent or tool step is running | Its execution recovers as it always does, and the run follows it. |
| Sleeping | It wakes when the time has come, even after a restart. |
| Waiting for a person | Still waiting. |

An agent or tool step that fails goes to `on_error`, or fails the run, unless it
has `retry`: `{"max": 1 to 5, "wait": "10s"}`, a pause of 1 second to 1 hour.
A failed try is repeated only if it changed nothing: it ended in failure (not
cancelled, not `UNKNOWN`) and every tool call it made was read-only or never
began. A call that changed something, was denied, or failed counts as a change,
so a retry never repeats a side effect and never asks a person the same
question again. While it waits the step shows as `SLEEPING`, with why the try
failed; the same record takes each new execution, and the count is kept in the
run's state, so a restart carries on where it was. Cancelling the run stops it.
When the tries run out, the step fails as it would without `retry`. A new try of a
step given text from outside still holds it, so what changes something asks first.

A run stopped by its time or token limit stops the execution it has going too.
`set_variable` refuses `NaN` and infinity, which JSON cannot hold: the step fails.

Runs begun before this engine existed have no state. The runner works it out
from their step records and carries on.

### Running another workflow

A `workflow` step names a workflow and gives it an input (text, with the usual
placeholders). When the step is reached, the runner makes a **run of its own**
for the newest saved version of that workflow, in the same transaction that
records the step, so a crash cannot leave a step with no run or two runs. The
child run is an ordinary run: it appears in the runs list, asks for its own
approvals, and can be opened from the step. It records its parent and its depth.

-   The step is done when the child completes, and its answer
    (`{{steps.ID.output}}`) is the answer of the child's last agent, tool, or
    workflow step, or empty.
-   Variables are not shared, but they can be passed on purpose. A workflow
    declares `params`, up to 16 names that are variables of its runs, each an empty
    text unless given. A workflow step may give values in `with` (name to text,
    which may use placeholders) and take variables back in `returns`, up to 16
    each. A returned variable is copied, with its type, into the calling run after
    the child completes, and is usable by the steps after it. Values given are text.
    When saving, a `with` name must be a param of the named workflow and a
    `returns` name a variable it can set (a param, a `set_variable`, or one
    that one of its own workflow steps takes back); at run time, a param the
    newest version no longer has, or a variable it did not in the end set, fails the
    step with that said. Changing params makes a new version of the workflow.
-   If the child fails or is cancelled, the step fails with the child's error,
    and an `on_error` handler may catch it. A step cannot be retried, since the
    child may have changed things.
-   Cancelling the parent cancels every child still going, and their running
    executions, in one transaction. Cancelling a child fails its parent's step.
-   Runs may be nested 3 deep. A deeper step fails, which also stops two
    workflows that run each other. A workflow may not name itself, and the name
    must exist when saved; if it is gone when the step is reached, the step fails.
-   A child uses the agents and permissions of its own definition. The parent's
    gives it nothing.

## 4. Running a tool

A `tool` step names an agent, one of its tools, and arguments. Aether creates an
execution for that agent whose single action is that call, with **no model
request**. The call is saved as a model response would be, then goes through the
usual path: the agent's permissions, schema validation, approval for anything
that changes something, limits, and `UNKNOWN` when the outcome is unclear.

So a workflow gets no power an agent lacks. Writing a file, running a command,
calling an MCP server, or fetching a page needs an agent that was given that
tool and folder, and asks the person the same way. The tool must be one of the
agent's tools when the workflow is saved, and again when it runs.

`notify` is a built-in tool that shows a notification on the Mac (`osascript`, on
macOS only): a `message` of up to 400 characters and a `title` of up to 80. It is
how a workflow says that something failed when nobody is watching:

```json
"on_error": [{"id": "tell", "type": "tool", "agent": "notifier", "tool": "notify",
  "arguments": {"title": "Workflow failed", "message": "{{vars.error_step}}: {{vars.error}}"}}]
```

It is marked read-only, so it asks nothing and may repeat after a crash: a
notification changes nothing on the Mac, and an unattended run could not wait for
an answer. That is a choice, and it has a cost: any agent given the tool can pop up
text without asking, and a loop can pop up many. Only an agent that was given it
can, its calls count against the run's limits, and the text is passed to the
script as arguments, never as part of it, with control characters removed.

`http_request` is a built-in tool for sending data (`POST`, `PUT`, `PATCH`,
`DELETE`) to a site on the agent's allowed hosts. It follows `web_fetch`'s
rules, and adds these: every request is approved, with the body shown; headers
cannot be set, so there are no credentials to leak; redirects are not followed;
and a request that may have been received but was not answered, or was answered
with a 5xx status, is `UNKNOWN`.

## 5. Triggers

Starting by hand needs no setup. Five triggers start runs by themselves, each
only once `enabled`: a **timer**, a **webhook**, a **folder** watch, a **mail**
watch, and **after** another workflow. Their state and history share
`workflow_timers` and `workflow_timer_log`, named by workflow and trigger id,
so they carry over to new versions.

A **timer** starts a run with the trigger's `input`, either every `every` (from
a minute to a week) or at the times of a `cron` expression in a `zone`.

A cron expression has five fields: minute, hour, day of the month, month, day of
the week. Each takes `*`, a number, a range `a-b`, a step `*/n` or `a-b/n`, or a
comma list; months and days may be names (`JAN`, `MON`); Sunday is 0 or 7. A day
of the month and a day of the week that are both given mean either, as in cron;
if one is `*`, the other decides. There is no `@daily` or seconds field, so
nothing fires more than once a minute. Times are by the clock of the zone, so
`0 9 * * *` stays 09:00 through a change to summer time; a time the change skips
is skipped that day, and one it repeats fires once; a zone whose clocks change at
midnight, so that a day has no 00:00, is no different. An expression with no time in
the next five years, such as 30 February, is refused. The parser is in
`internal/workflow/cron.go`, with no new dependency.

-   It does nothing until `enabled` is true. Saving a schedule that is off
    starts nothing. Switched off and on again, it counts from that moment.
-   A trigger taken out of its workflow is forgotten: its schedule, and a
    webhook's secret, do not come back with a new one of the same id.
-   It runs only while the daemon runs. Times missed while Aether was off give
    one run when it can, however many were missed; with `missed: "skip"`, none:
    it waits for its next time.
-   It starts nothing while its last run is still going, so runs cannot pile up.
-   Each firing is claimed in the database before the run is made, so a crash can
    lose a firing but never repeat one, and two runners cannot both fire.
-   A timer belongs to a workflow name and trigger id, so it keeps its schedule
    through new versions, and starts runs of the newest. If a new version changes
    the schedule itself (`every`, `cron`, or `zone`), the timer starts counting again
    from that moment, rather than firing once at its old time. The schedule it was
    worked out from is kept in `workflow_timers.spec`.
-   Each time a timer comes due it writes one line of history: `STARTED` (with
    the run), `SKIPPED` (its last run was still going), or `FAILED` (no run could
    be made, with why). The latest 50 of each timer are kept, in
    `workflow_timer_log`. `GET /v1/workflows/{id}/timers`, `aether workflow timers
    NAME`, and the builder's "Trigger activity" show them, with when each timer
    fires next. A write to the history that fails is logged and never stops a timer.
-   A run it starts records the trigger's id, and the page says so in the list
    and in the run.

A **webhook** lets a program on this Mac start a run: a script, a Shortcut, or
another app. It sends a POST to `/v1/hooks/{workflow}/{trigger}` with the
webhook's secret in `X-Aether-Secret`, and the body becomes the input.

-   The route sits outside the session and token check, since the secret is
    its only key. The secret is 32 random bytes, shown once when made (on the page,
    or `aether workflow hook-secret`), and kept only as a SHA-256 hash in
    `workflow_hook_secrets`, compared in constant time. Making a new one ends the
    old one. Making one needs the token or an admin session.
-   A call whose `Host` is not a loopback address, or that carries an `Origin`,
    is refused, so a web page cannot use the address, even through DNS
    rebinding. A page also cannot set the secret header without a CORS preflight
    the daemon never allows.
-   Like a timer, it starts nothing while its last run is still going: the call
    gets `429` with `Retry-After`, and the caller may try again. A lock makes the
    check and the start one step, so two calls at once start one run.
-   Refused calls are written to the history as `REFUSED`, so a wrong secret
    shows up in "Trigger activity".

A **folder** trigger starts a run for each new file in a folder, with its full
path as the input. The runner looks at the same pass as the timers, every 5
seconds.

-   The names it has seen are kept in `workflow_folder_seen`, so a restart
    neither repeats a file nor misses one that arrived while Aether was off.
-   Switched on, or pointed at another folder or pattern, it first records
    what is there and starts nothing (`WATCHING`). Switched off, it marks itself
    `off`, so switching it on again also starts from what is there then.
-   A new file counts once it has been unchanged for 2 seconds, so a download
    or a copy is not taken half done; known partial-download names are
    skipped. At most 5 runs start at a look; the rest wait for the next.
-   It reads only the folder's listing: names, kinds, and times. What a run does
    with the file is up to its steps and the agents' permissions.
-   A folder it cannot read is noted once in the history, not every 5 seconds,
    until it can be read again. macOS may ask before letting the daemon see
    folders such as Downloads or Documents.

A **mail** watch (admins' accounts only) looks at the inbox every `every`
(1 minute to 1 hour, 5 minutes if empty) and starts a run for each new mail
whose sender contains `from` and subject contains `subject`. The input is the
mail's number, sender, subject and time; a `mail_read` step gives its text.

-   It reads the last two days, at most 30 mails, from the mail server
    (`tools.Runtime.RecentMail`), given to the runner as `Runner.Mail`.
-   The numbers belong to one inbox (an address and its UIDVALIDITY), kept
    with the mail seen: in another inbox it starts afresh.
-   Seen mail is kept like a folder's names, the latest 500, so that mail that
    comes back into view (moved to the inbox again, or older mail once newer is
    deleted) is not taken for new; each mail is claimed before its run is made,
    so a crash may lose a run but never start one twice.
-   A look goes on in the background, for up to a minute, so a slow server holds
    up no run. After one that fails, it waits for its next time like any other:
    a server asked every few seconds with a password it refuses locks the account.
-   Switched on, or with changed filters, it first records what is there
    (`WATCHING`). At most 5 runs start at a look, the oldest mail first.
-   A run it starts holds text from outside: its agent steps' calls that are
    not quiet ask first.

An **after** trigger follows each way a run can end: done, failed, stopped by a
limit, or its question left unanswered. Its run's input is the last answer, or, if
there was none, a line that says so.

Triggers from other services are not built. A listener that accepts events
from outside would widen what can start work on this Mac, and Aether listens
only on loopback unless `-public-url` is set for webhooks.

## 6. Limits

| Limit | Value |
|---|---|
| Steps in a definition, counting those inside others | 100 |
| Depth of blocks | 5 |
| Step records in one run | 500 |
| Control steps in one run | 20,000 |
| `while` passes | 100 |
| `for_each` items | 100 (50 unless set) |
| Variables | 64, each 64 KiB, 256 KiB in all |
| Text of a step | 16 KiB; a prompt, 256 KiB |
| Tool arguments | 32 KiB |
| Sleep | 7 days |
| Retries of a step | 5, each after 1 second to 1 hour |
| Runs inside one another | 3 deep |
| Time of one run | optional `limits.max_minutes`, up to 7 days |
| Runs at once | optional `limits.one_at_a_time`: later runs wait their turn, in the order made (webhook calls too, up to 100); runs a workflow step starts never wait |
| Tokens of one run | optional `limits.max_tokens`, 1,000 to 10,000,000 |
| Tokens of one execution | 200,000 (`aetherd -max-tokens`, 0 for none) |
| Timers on a workflow | 5, each 1 minute to 7 days |

A workflow may have `limits`: `max_minutes`, how long a run may last from when
it starts (time asleep or waiting for a person counts), and `max_tokens`, the
tokens, input and output, that the executions of the run's own steps may use in all.
A run over a limit is failed with a reason that names it, and the runs its workflow
steps started and their running executions are cancelled, in one transaction. A run
waiting for a person is held to its limits too. The tokens are read from what the
model reported, so a step in progress may take a run over before it stops, and a
run started by a workflow step has limits of its own. Changing limits makes a new
version. Neither is set by default, so a run waits as long as it must, as before;
the per-execution cap in `aetherd` always applies.

## 7. API and page

`PUT /v1/workflows` takes `{name, steps, triggers?}`. `GET /v1/workflow-nodes`
lists the step types for the builder. A run shows its step records, with
`position`, `block`, `error` and `wake_at`, and its variables (shortened).
See `contracts/api.md`.

`aether workflow add FILE`, `list`, `timers`, `nodes`, `run`, `approve`, `deny`.

**Export and import.** The builder's Export saves a workflow as `NAME.json`, the same
JSON that `aether workflow add` reads, and `aether workflow export NAME` prints it.
Duplicate opens a copy as a new, unsaved workflow. Import (on a new workflow) reads
a file into the editor without saving it. Timers in an export, a copy, or an import
are switched off, since a file from somewhere else must not start work by itself.
The daemon checks an imported workflow fully when you save it.

**Versions.** Every change makes a new version; older ones are kept (under the name
with `~` and their ID) and runs keep the version they began with.
`GET /v1/workflows/{id}/versions` lists them all, newest first, from any one's ID. The
builder's "Versions" shows what each changed from the one before: steps added,
removed, or changed (by field), and changes to params, limits, and triggers. "Load
into the editor" puts an earlier version in the editor without saving it; saving
then makes a new version, so history is never rewritten. The comparison is done by
the page and is advice.

**Trying one step.** `POST /v1/workflow-test` takes an agent or tool `step` and a
`sample` (`input`, `outputs` by step id, `vars` by name), fills the step's text in
exactly as a run would, and starts an ordinary execution of it: the agent given
the text, or one call of its tool with no model. It has the agent's permissions,
asks for the same approvals, counts against the same queue limit, and saves
nothing about a workflow. A value the sample lacks is a 400 that names it. A
variable in the sample that is valid JSON is read as JSON, so `{{vars.box.size}}`
works; any other text is a string. The builder's "Try this step" asks for a sample
of each value the step uses, and links to the run it starts.

The page's builder shows steps as cards with their blocks indented inside them.
Its checks are advice; the daemon's check has the last word. It keeps what it was
given: a setting a step was saved without stays left out, and is not filled in with
what a new step starts with. A step's new name is put wherever its answer was used,
and the steps of a copied block use each other's answers, not the first block's.

## 8. Tables

`workflows` (with `triggers`), `workflow_runs` (with `engine`, `version`, the
trigger, the parent run and its depth),
`workflow_steps` (one row per step record, with the run a workflow step started), `workflow_timers`; and
`executions` has `script_tool` and `script_arguments` for tool steps.

## 9. Testing

-   The interpreter runs without a database or clock, with every branch, loop,
    handler, limit, and restart at each wait.
-   The runner runs against a real database and the real tools, with a clock
    that tests move: loops, sleeping, restarts mid-loop, two runners, approvals,
    cancels, old runs, timers.
-   The page test builds a workflow with a branch, a loop, an approval, a tool
    step and a timer in Chrome, and runs it.

## 10. Decisions

-   **Blocks, not a graph.** A tree can be checked for the things that matter
    (every variable set before use, no loops that are not loops) and drawn as a
    list. A graph allows parallel branches and jumps back, at a large cost in
    checking and in showing it.
-   **Comparisons, not expressions.** An expression language is a way for text
    from a model to run logic. The comparisons are enough for choices and keep
    the definition something a person can read.
-   **State in the database, steps pure.** It is what makes crash recovery a
    property of the design, not a feature added to each step.
-   **A tool step is an execution.** One path for permissions, approvals, and
    uncertain outcomes, rather than a second runner of tools with its own.
-   **Timers off by default, and only while running.** Unattended work is
    where a mistake costs the most.
-   **Retry only what changed nothing.** A failed try is repeated only if every
    tool call it made was read-only or never began, so a retry cannot repeat a side
    effect or ask a person the same question twice.
-   **`notify` asks nothing.** It is marked read-only so that an unattended run
    can tell a person about a failure. The cost is that any agent given the tool
    can show text without asking. Making it ask would stall unattended runs.
-   **A sub-workflow is a run of its own.** It has its own approvals, can be opened
    and cancelled, and shares only what is passed through `with` and `returns`.

## Known limits

-   **`notify` has been tested only up to the call to `osascript`.** A test checks
    that text reaches the script as arguments, unchanged. No test shows a real
    notification, so that nothing pops up during tests.
-   **A sub-workflow check at saving is advice.** The named workflow, its params, and
    the variables it sets can change afterwards. The step then fails when it runs, and
    says why.
-   **Variables given to a sub-workflow are text.** A `returns` variable keeps its
    type.

## 11. Left out

`go_back`, and parallel branches of steps inside one run. Each could be added
on this design; none is needed for it to work. (Added later: webhook and
folder triggers, after triggers, web requests and notifications as tool steps,
classify, extract, code, data and file-wait steps, and parallel runs of whole
workflows.)
