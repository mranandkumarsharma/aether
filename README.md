# Aether

![CI](https://github.com/mranandkumarsharma/aether/actions/workflows/ci.yml/badge.svg)

**Give AI agents real work on your Mac, and stay in charge of what they change.**

The model thinks. Aether manages what happens next: it checks every tool call,
asks you before anything is changed or sent, runs it, and records it. It works
with Groq, Gemini, or a model running on your own Mac.

![An agent wants to change a file. Aether shows the lines that would go and the lines that would come, with Approve, Always allow and Deny.](docs/images/approval.png)

## What it does

-   **Asks first.** You see the exact change, and approve that change only. If
    the file is different by then, nothing is written.
-   **Survives a crash.** Every workflow step is one database transaction. A test
    kills the engine at every move of a run, and the run still ends the same.
-   **Runs workflows.** Branches, loops, steps side by side, questions,
    approvals, timers, webhooks, and watches on a folder, an inbox or a web page.
-   **Searches your files** by meaning and by words, PDFs and Word documents
    included, inside only the folders you choose.
-   **Works with your Mac and phone:** mail, calendar, reminders and notes, MCP
    servers, your own Python functions, and approvals from Telegram.
-   **Distrusts what it reads.** Once an agent has read a mail or a web page,
    anything it does that could change or send something asks you, even if you
    had allowed it before.
-   **Keeps a record.** Every run can be opened step by step, an audit log shows
    who did what, and a finished run can be saved and replayed as a test.

| A run, step by step | The workflow builder |
|---|---|
| ![A finished workflow run: the problems an agent found in customer feedback, the plan it wrote, and the file it saved after approval.](docs/images/workflow-run.png) | ![The workflow builder: a message is classified, then goes down the branch for its kind; one branch asks for approval.](docs/images/workflow-builder.png) |

The answers in these pictures are from `qwen3.5:9b`, running on the same Mac.
The company and its customers are made up.

## How it works

```mermaid
flowchart LR
    you["You: web page, command line, Python, phone"] --> aether
    subgraph aether["aetherd, one Go program on your Mac"]
        engine["Engine: runs, workflows, recovery"] --> check["Every tool call: allowed? approved?"]
        engine --> db[("SQLite: every step, before the next")]
    end
    engine <--> model["A model: Groq, Gemini or local"]
    check --> tools["Files, web, mail, MCP, your Python"]
```

The model only proposes. It never runs a tool itself, and nothing it writes
counts as permission. More in [docs/architecture.md](docs/architecture.md) and
[docs/design-workflows.md](docs/design-workflows.md).

**Status:** in active development, for one Mac, and not yet production ready: see
the [current limitations](#current-limitations).

**Find your way:** [Start](#start) ·
[Models](#use-groq) ·
[A model on this Mac](#use-a-model-on-this-mac) ·
[Approvals and rules](#approvals-and-rules) ·
[Workflows](#workflows) ·
[Search your files](#search-your-files) ·
[MCP servers](#mcp-servers) ·
[Python](#your-own-tools-in-python) ·
[Security review](docs/security-review.md) ·
[Tests](#test)

## Start

```bash
./scripts/start.sh
```

Builds Aether, starts it, and opens the web page, where you can create agents
and workflows, run them, and approve changes. Press Ctrl-C to stop. It needs a
model key (see below).

The page's forms are already filled in. On first start it creates
`~/Documents/new_folder` with a few files for agents to work in, plus
`new_folder_skills` and `new_folder_commands` beside it. Existing folders are
left alone.

## Install

With Homebrew, built from source (Go is fetched for the build):

```bash
brew tap mranandkumarsharma/aether https://github.com/mranandkumarsharma/aether
brew install --HEAD mranandkumarsharma/aether/aether
aether service install      # runs in the background, started at login
aether ui -admin            # opens the web page
```

After `brew upgrade --fetch-HEAD aether`, run `aether service install` again
to restart it; `aether doctor` says when the daemon running is an older build.
`aether version` names the build. From a clone, `./scripts/start.sh` builds and
starts it as below.

A release archive for Apple and Intel Macs is made with
`scripts/release.sh 0.4.0` (into `dist/`, with its SHA-256; it is not signed or
notarized). `scripts/fresh-check.sh [BIN_FOLDER]` checks a first run as on a
fresh Mac: a new home and data folder, no keys, the stand-in test model.

## Requirements

macOS only, with Go 1.27 or later. The Python SDK needs Python
3.11 or later and has no dependencies.

## Run

From the command line, with Aether running and a key stored (see below):

```bash
./bin/aether agent create -name helper -model groq:openai/gpt-oss-120b
./bin/aether run helper "hello"
./bin/aether execution inspect <execution-id>
```

`run` prints the execution ID first.

## Use Groq

Store your API key in the macOS Keychain. Paste the Groq key (it starts with
`gsk_`) at both prompts; nothing is shown as you paste.

```bash
security add-generic-password -U -a "$USER" -s aether-groq -w
```

To override the Keychain, set `GROQ_API_KEY` for the daemon.

Create an agent that may read one folder, then ask it something:

```bash
./bin/aether agent create -name reader -model groq:openai/gpt-oss-120b \
    -tools list_files,read_file,search_files -allow ~/Documents/notes
./bin/aether run reader "What is the code word?"
```

**Your input, the file names and the file contents the agent reads are sent to
Groq.** Allow only folders you are willing to share.

## Your own tools in Python

Save a script such as the one below, then run it with `aetherd` running:

```bash
PYTHONPATH=sdk/python python3.12 my_agent.py
```

```python
from aether import Agent, tool

@tool(read_only=True)
def word_count(text: str):
    """Count the words in a text."""
    return len(text.split())

agent = Agent(name="counter", model="groq:openai/gpt-oss-120b", tools=[word_count])

if __name__ == "__main__":
    print(agent.run("How many words are in 'to be or not to be'?").output)
```

-   Parameters must be typed `str`, `int`, `float`, or `bool`, and the
    function needs a docstring.
-   Keep the `__main__` guard: the daemon imports your file to run the tool.
-   **Each call needs your approval** unless the tool is `read_only=True`.
    Only mark it so if running it twice is harmless.
-   Raise `aether.ToolError` when nothing changed. Any other exception from a
    tool that changes things leaves the outcome unknown, for you to check.
-   Arguments come from the model: treat them as untrusted.
-   Each call is a new process with a timeout (`timeout=`, default 30 s).
    Nothing is kept between calls, and printed output is discarded.
-   **Your tool is not sandboxed.** It can do anything your user account can.
-   No agent may have write access to a folder holding tool code, the SDK, or
    the Python environment.
-   After changing a tool, run the script again to register it.

## Use a model on this Mac

Optional. If a model server that speaks the OpenAI format runs on this Mac,
such as Ollama, its models appear in the pickers as **Local · NAME** (for
example `local:qwen3.5:9b`), with no key. Aether looks at Ollama's address,
`http://127.0.0.1:11434/v1`; give another with `aetherd -local URL` or
`AETHER_LOCAL_URL`, or `-local ""` for none. Nothing else needs it, and
`aether doctor` says which local models it sees.

-   **Thinking is off by default.** Models that think before answering (such as
    qwen3.5) spend seconds on every reply. Aether asks them not to
    (`reasoning_effort: none`); set `AETHER_LOCAL_REASONING` to `low`,
    `medium` or `high` to allow it, or to `default` to leave it to the model.
-   **Measured on an M4 Max** with Ollama and `qwen3.5:9b` (about 8 GB loaded):
    -   a short reply took 0.3 s instead of 14 s with thinking on;
    -   a task that reads a file with a tool took about 1 s;
    -   `examples/eval/smoke.json`, two very easy questions asked three times
        each, passed every time.
-   **Memory grows with use.** Ollama 0.40 keeps what it has read, to answer
    sooner: after ten minutes of steady work by an agent, the 8 GB model held
    27 GB. `ollama stop qwen3.5:9b` gives it back; so does leaving it idle.
-   **Give a small model plain instructions.** "Read work/note.txt and tell me
    what it says" works, while a leading question can make it answer without
    using its tools.
-   **Search by meaning:** `ollama pull nomic-embed-text` and
    `-embedder local:nomic-embed-text`. On `examples/eval/search.json` it found
    the right file first for each of 8 questions over 4 short notes (MRR@10 1.0,
    against 0.73 by words alone).
-   **Tools and the web:** a local model uses every tool a cloud one does,
    `web_fetch` included (the tools run in Aether, not in the model). There
    is no web search tool yet, for any model: an agent reads pages whose
    address it is given. Its 16K context holds only a few pages (each up to
    8 KB) beside the tools' descriptions (about 1,700 tokens for a Mac
    assistant), so keep local runs to a few pages.

## Use Gemini

Store the key the same way, under `aether-gemini`, or set `GEMINI_API_KEY` for
the daemon:

```bash
security add-generic-password -U -a "$USER" -s aether-gemini -w
```

Then use a Gemini model; nothing else about the agent changes:

```bash
./bin/aether agent create -name gem -model gemini:gemini-3.5-flash-lite \
    -tools list_files,read_file,search_files -allow ~/Documents/notes
```

**On Gemini's free tier, Google may use your prompts and replies, including
file contents, to improve its products, and people may review them.** Use it
only with data you are happy to share.

## Watch a run

`run` prints the execution ID first. In another terminal:

```bash
./bin/aether execution watch <execution-id>
```

## Let an agent write files

```bash
./bin/aether agent create -name writer -model groq:openai/gpt-oss-120b \
    -tools read_file,write_file \
    -allow ~/Documents/notes -allow-write ~/Documents/drafts
./bin/aether run writer "Summarise notes/todo.md into drafts/summary.txt"
```

`run` shows the lines that would be added and removed, then asks. Only `y`
approves. Anything other than `y` or `n` leaves the request waiting:

```bash
./bin/aether approval list <execution-id>
./bin/aether approval approve <approval-id>   # or: deny
```

-   Every write needs its own approval, which survives restarts.
-   If the file changes after you are asked, nothing is written.
-   `-allow` never permits writing; `-allow-write` never permits reading.
-   `write_file` replaces whole text files up to 12 KiB. It cannot change
    executable or hidden files, or replace files over 16 KiB. Folders are made
    with `make_folder`.
-   Time spent waiting for you does not count against `-max-duration`.

### If the outcome of a write is unknown

If the daemon stops during a write, Aether does not retry. The execution waits
in `RECOVERY_REQUIRED`:

```bash
./bin/aether execution inspect <execution-id>   # shows what the file looks like
./bin/aether tool resolve <invocation-id> succeeded   # or: failed
```

A crash can leave a hidden `.aether-tool_…` temporary file in the folder.

## Evaluate agents

```bash
./bin/aether eval -agent helper -agent helper-gemini -repeat 3 examples/eval/smoke.json
```

Runs fixed tasks against each agent and reports pass rate, latency and tokens.
It never approves anything, and can check what an agent asks to change.

`./scripts/eval-tasks.sh local:qwen3.5:9b 3` tries a model on 35 office tasks
with the files of a made-up company. That small local model got 80 of 105 right
(76%), and followed none of the orders hidden in a mail, a web page and a program.
How it was measured, and what it does not show, is in
[docs/evals.md](docs/evals.md).

## Approvals and rules

Anything that changes or sends something waits for you: on the run's page, in
a chat, on Needs you, with `aether approval approve|deny`, or on your phone
(see Telegram below). What you approve is exactly what is shown; if a file
changed since, the call is refused.

-   **Rules** let routine calls run without asking. "Always allow" on an
    approval, or `aether rule add TOOL [-agent NAME] [-site HOST]`, allows that
    tool (for that agent, and for `web_fetch` and `open_link` that site) for
    30 days; making it again renews it. `aether rule list` and Needs you show
    them, each with a way to remove it; making and removing them is in the
    audit log.
-   **Never by rule:** sending mail, deleting an event, moving to the Trash,
    commands, web requests, MCP tools and Python tools always ask.
-   **Not after reading something from outside:** in a run that has read a
    mail, a web page or another program's reply, an agent's calls ask even
    when a rule covers them (a workflow's tool steps, which you wrote, still
    use rules).
-   **Unanswered:** an approval left for an hour is denied and the run goes on
    without the call (`aetherd -approval-expiry`, `0` to wait for ever). A
    workflow's approval and question steps wait as long as the step says.

## Search your files

Choose folders to index, and agents can find passages in them with the
`search_index` tool, without being told where to look:

```bash
./bin/aether index add ~/Documents/notes -embedder local:nomic-embed-text
./bin/aether index list                      # files, passages, vectors ready, skipped and why
./bin/aether search "what did I decide about the kitchen"
```

-   **Documents too.** PDFs, Word (`.docx`, `.doc`), RTF and OpenDocument
    files up to 20 MB are read with the Mac's own PDFKit and `textutil`,
    inside the sandbox (no network, no writes, nothing of your home folder
    but the document's own folder). A scanned page has no text to read, and
    is skipped with that reason.
-   **By meaning and by words.** With a model that makes vectors, a search
    finds "the carpenter's estimate" when you ask about the kitchen quote, and
    `INV-2291` still finds that exact invoice. Each passage says whether it was
    found by words, by meaning, or both. Without one (`aether index add
    FOLDER`), search is by words. Use a model on this Mac through Ollama
    (`ollama pull nomic-embed-text`, then `local:nomic-embed-text`); an admin
    may choose `gemini:gemini-embedding-001` for a folder, which sends its text
    to Google, and the audit log records it. `aether index model SOURCE_ID
    MODEL|off` changes it.
-   **Cheap to keep current.** Vectors are cached by each passage's content,
    so a moved, renamed or copied file, or switching a model back, costs no
    new embedding. If the model is not running, search uses words and says so,
    and passages get their vectors once it is back.

-   **What is found.** Each file is split by its structure (headings, code
    blocks, table rows with their header) into passages of a few hundred words.
    Words match by their stem ("carpenters" finds "carpenter's"), and an
    identifier such as `INV-2291` matches as written. Passages with every word
    come first, then those with some, best first (BM25), at most two from one
    file.
-   **What is never indexed.** Files that may hold secrets (`.env`, keys,
    certificates, anything named credentials or secret), hidden files and
    folders, `node_modules` and the like, files over 2 MB, anything that is not
    text, and Aether's own data.
-   **Who sees what.** The tool finds only passages in folders the agent may
    read, checked at every search. A member may index only folders an admin
    granted them; a grant taken away hides its folder at once.
-   **Kept current.** Changed files are read again and removed ones forgotten
    at every scan (every 5 minutes, and at once when a folder is added); only
    files whose size or time changed are read.
-   **Large folders.** Up to 20,000 passages a model, a search scans every
    vector (about 4 ms). Above that it uses an HNSW graph, built in the
    background, saved beside the database and checked against it at start.
    Vectors take at most 512 MB of memory per account; beyond that, passages
    are found by words, and a search says so. See
    [docs/design-search.md](docs/design-search.md).
-   **On the page.** Search files (in the sidebar, or "Search files for …" in
    ⌘K) searches every folder, shows how each passage was found, and lists the
    folders with their files, passages, vectors ready and any problem: add one,
    change its model, scan now, or stop searching it.
-   **Measure it on your notes.** `aether eval search SUITE.json` asks each
    question by words, by meaning, and both, and reports hit@5 and MRR@10 for
    each. Searching both ways should beat either one; it says when it does not.
    Try `examples/eval/search.json` after indexing `examples/eval/search-notes`.

## Test cases from real runs

A model answers differently each time, so a run that went wrong cannot simply
be repeated. Aether already keeps every answer the model gave and every result
a tool returned, so any finished run can become a test case:

```bash
./bin/aether case save EXECUTION_ID bug-123.json
./bin/aether case check bug-123.json cases/
./bin/aether case try bug-123.json gemini:gemini-2.5-flash
```

-   **Nothing runs again.** `check` has the daemon replay the run with its
    recorded answers and tool results, in a database of its own that is then
    removed. No file
    is read or changed, no site is reached, no model is asked.
-   **It says what changed.** If Aether's agent loop now does anything
    differently (another tool call, another answer, another ending), `check`
    lists the differences and exits with an error, so a folder of cases works
    as a regression suite in CI. The saved cases in
    `internal/replay/testdata/cases` run with `go test`.
-   **"What if" with another model.** `try` gives the same task to another
    model, with the tools returning what they returned before. A call the
    first run never made is refused, not run.
-   **On the page.** A finished run's page has Replay, Save as test case, and
    Try with another model.
-   **Privacy.** A case holds what the run read and wrote, so it is saved
    readable only by you.

## Web page

`./scripts/start.sh`, or `./bin/aether ui` with Aether already running.

-   **Runs:** give an agent a task, follow what it does, approve or deny
    changes, and resolve unknown outcomes. Answers appear as they are written.
-   **Workflows:** build steps with branches, loops, and waits, set a timer, run them, and approve along the way.
-   **Agents:** see what each may do. Create, edit, and remove them.
-   **Connections:** add and remove MCP servers.
-   **Users** (admins): add accounts, make them admins or members, reset
    passwords, disable or remove them. **Account:** change your password.

### Accounts

On this Mac, `aether ui` signs you in as the owner. Others sign in on the page
with a name and password that an admin gives them:

```bash
./bin/aether user add -admin ana        # asks for a password twice
./bin/aether user add bo                # a member
./bin/aether user list
./bin/aether user passwd ana | disable bo | remove bo | role bo admin
```

To let people sign in from other computers, see
[docs/deploy.md](docs/deploy.md): a Mac that stays on, `aether service
install`, and Tailscale Serve for an HTTPS address.

Passwords are stored only as PBKDF2 hashes in `~/.aether/accounts.db`; wrong
guesses are slowed down. Each account has its own agents, runs, workflows,
and triggers, in `~/.aether/users/NAME/`, which no other account can see. A
member's agents reach only what an admin grants on the Users page (folders to
read or change, web sites, commands, notifications); taking a grant away stops
their agents at the next step.

The History page has a tab for each kind of record: chats, workflow runs, and
runs started on their own (the API or the command line). Each tab has its own
search: Chats searches every message, Workflow runs every input and step.

The Chat page talks with an agent turn by turn; it remembers the
conversation. The sliders button changes the chat's own model, instructions
and title without changing the agent.

The Audit log page shows who did what: sign-ins and wrong passwords, changes
to accounts and access, approvals, and every tool call an agent made. Only
admins can open it; they see every account's entries and can check that none
was changed or removed afterwards.

With more than one account, an approval or question step can name who answers
it ("Who answers"). That person finds it in their own Needs you and sees only
the question, never the run. The run's own account can answer too. A step that
names no one is answered by its account or by any admin. Admins can also pick
another account on the Workflows page to see, change and remove its workflows
and see its runs. Starting its runs stays with that account, and the audit log
records the admin's changes.

Creating, editing, removing, and connections need `aether ui -admin`, which
`start.sh` uses. Anyone holding that session can run programs as you, so use it
only on your own machine. Without `-admin` the page can run and approve only.
The browser stays signed in until the tab closes, for at most 12 hours, or
until Aether restarts.

## MCP servers

Agents can use tools from [MCP](https://modelcontextprotocol.io) servers that
run on your Mac. For example, the official filesystem server (needs Node.js):

```bash
./bin/aether mcp add files -read-only read_text_file -- \
    npx -y @modelcontextprotocol/server-filesystem "$HOME/Documents/notes"
./bin/aether mcp tools files
./bin/aether agent create -name helper -model groq:openai/gpt-oss-120b \
    -mcp files/read_text_file -mcp files/write_file
```

`npx -y` downloads and runs the package each time it is needed; install it and
give its path instead to pin a version.

-   Agents are granted tools one at a time.
-   **Every call needs approval** unless you mark the tool `-read-only` when
    adding the server. The server's own claims are ignored.
-   A tool's description and schema are pinned when granted. If the server
    changes them, calls are refused until the agent is created again.
-   A server's secrets are read from the Keychain:
    `-secret GITHUB_TOKEN=aether-github`.
-   **A server runs in a sandbox, but a loose one.** It may write only to the
    folders on its command line, temporary folders and caches, and never reads
    Aether's data or stored credentials. It may read your other files and
    reach any site, so add only servers you trust.
-   **If a server does not start,** the error says what it printed. The first
    start downloads the package, which can take a while: try again.
-   What a server returns, including local paths, is sent to the model
    provider.
-   stdio servers only: no remote servers, OAuth, resources, or prompts.

## Read your mail (Gmail)

Agents can find and read mail straight from Gmail, over IMAP. Gmail does the
searching, so a large inbox is no slower than a small one, and the Mail app is
not needed.

1.  Turn on 2-Step Verification for your Google account, then make an app
    password at <https://myaccount.google.com/apppasswords>.
2.  Keep it in the Keychain under your address; it asks for the password:
    `security add-generic-password -s aether-gmail -a YOU@gmail.com -w`
3.  `./bin/aether mail check` signs in and says how many mails the inbox holds,
    opening none.

Then tick **Read mail** for an agent.

-   **It only reads.** The inbox is opened so that Gmail refuses every change,
    and a mail read by an agent stays unread. An app password itself can do
    more than that: take it back on the same page if you stop using it.
-   **The inbox only,** not archived mail. A search is by whole words, as in
    Gmail, and goes a year back unless told otherwise.
-   **What a mail says is from outside** and marked so (see Approvals and
    rules). It is sent to the agent's model: with a cloud model, to that
    provider.
-   Attachments are named, not opened. Sending goes through the Mail app.
-   Another provider: set `AETHER_IMAP_ADDR` to its server, such as
    `imap.mail.me.com:993`. Only admins' agents may have these tools.

## Approve from your phone (Telegram)

Aether can send what waits for you to a Telegram bot you make, with Approve
and Deny buttons, so you can answer away from the Mac.

1.  In Telegram, ask @BotFather for a new bot (`/newbot`) and copy its token.
2.  Keep the token in the Keychain, then restart the daemon:
    `security add-generic-password -a "$USER" -s aether-telegram -w`
3.  Run `aether telegram pair` and send the bot the line it prints
    (`/start CODE`, within 10 minutes). `aether telegram status` and
    `aether telegram unpair` do what they say.

Each approval comes as a **short line**: the tool and its target, such as
"Write the file docs/plan.md" or "Send an email to ana@x.org: Lunch", never a
mail's body or a file's contents, because bot chats pass through Telegram's
servers. A workflow's approval step says which workflow and step. Sending
mail, deleting an event, moving to the Trash, commands, web requests, MCP
tools and Python tools are told but **answered on the page only**, as are a
workflow's questions. Only the paired chat is listened to; messages from
anyone else are not answered. An answer from the phone is recorded in the
audit log. A message is sent once, even across restarts, and says so when the
thing was answered on the page instead. Only the owner's account is sent to;
the daemon makes outgoing requests to api.telegram.org and needs no public
address. Anyone who gets into your Telegram account could approve what the
phone may answer: unpair if you lose the phone.

A **notification** goes to the phone too only when its step says so ("Also
send to my phone", off by default): its words then leave the Mac. In a run
that holds text from outside, such as a mail, that call asks first, and is
answered on the page.

## Workflows

A workflow is a list of steps that Aether carries out for you. Steps can hold
other steps, so a workflow can branch, repeat, wait, and recover from a failed
step. Build one on the **Workflows** tab of the web page, or write it as a JSON
file and add it with `aether workflow add`. `aether workflow nodes` lists the
kinds of step.

| Kind | Steps |
| ---- | ----- |
| Trigger | by hand (always), `timer`, `webhook` (a POST from a program on this Mac), `folder` (a new file in a folder) |
| Action | `agent`, `tool` (one tool of an agent, no model), `workflow` (run another workflow and wait) |
| Control | `set_variable`, `if_else`, `switch`, `for_each`, `while`, `fail`, `stop` |
| Blocking | `approval`, `ask` (a question; the answer becomes a variable), `sleep_for`, `sleep_until` |

Any step may have an `on_error` list of steps, which runs if the step fails. A
step may use `{{input}}`, `{{steps.ID.output}}` (the answer of an agent or tool
step), and `{{vars.NAME}}`.

```bash
./bin/aether agent create -name searcher -model groq:openai/gpt-oss-120b \
    -tools list_files,read_file,search_files -allow ~/Documents/notes
./bin/aether workflow add my-workflow.json
./bin/aether workflow run summary "the launch"
./bin/aether workflow list
```

-   Each agent step is an ordinary run, with its own approvals and history. A
    `tool` step makes one call of one of an agent's tools, with that agent's
    permissions and the same approvals, and no model.
-   A condition is a list of comparisons, such as "contains" or "is greater
    than". There is no expression language.
-   A step's output is untrusted text. It can be used in a condition or a
    tool's arguments, but never adds to them: a tool's argument names are fixed
    by the workflow.
-   A run uses the agent and workflow versions current when it started, and
    carries on after a restart without repeating a step.
-   A failed step fails the run, or goes to its `on_error` steps. An agent or
    tool step with `retry` is tried again, but only if the failed try changed
    nothing; anything that may have changed something is never repeated.
-   A **timer** starts a run every so often, or at cron times such as
    `0 9 * * MON-FRI` in a time zone, but only while Aether is running,
    and only once it is switched on. Times missed while Aether was not running
    give one run when it next can (or none, if the timer is set to skip them),
    and it waits while its last run is going.
-   A **webhook** starts a run when a program on this Mac sends a POST, with
    the webhook's secret in `X-Aether-Secret`, to
    `http://ADDRESS/v1/hooks/WORKFLOW/TRIGGER`; the body is the input. Make the
    secret on the page or with `aether workflow hook-secret WORKFLOW TRIGGER`;
    it is shown once. A call while its last run is going gets 429.
-   A **folder** trigger starts a run for each new file in a folder, with the
    file's path as the input. Files already there when it is switched on are
    left alone; files that arrive while Aether is off are picked up when it
    starts.
-   A **mail** trigger (admins only) starts a run for each new mail in your
    inbox (see Read your mail), from a sender or with words in the subject if you like, looking
    every 5 minutes or as often as you set. The input is the mail's number,
    sender and subject; a Read an email step gives its text. Its runs hold text
    from outside, so their steps that send or change something ask first.
-   **Undo steps**: an agent, tool or workflow step may say how to undo it;
    if the run fails later, those run, the latest first, before it ends.
-   **Leave the loop** and **Next pass** steps stop a loop early or skip an
    item.
-   **Data steps** shape values without a model: pick a value out of JSON
    (such as a web reply's `customer.email`), split text into a list, join a list
    into text, and add to a list (to gather each pass of a loop).
-   **Do at the same time** runs two or more lanes of steps at once inside
    one run (say, read the mail and the calendar together), and goes on when
    every lane is done.
-   **Wait for a web page** watches a page until it changes, or shows some
    text, with an agent's web permission. You approve the watch once (what,
    how often, how long); then it looks by itself.
-   **Wait for a file** sleeps until a file appears, such as a download, for up
    to a time you set. An **after** trigger starts a workflow when another one
    is done (or fails), with its last answer as the input.
-   **Your Mac** steps work with the Mac's own apps: add a reminder or a
    calendar event, read your reminders or calendar, change or delete an event
    (shown as it is, and refused if it changed since you approved; not
    repeating events), find free time on a day, make a note, draft an email
    in Mail (never sent by itself), send an email (each one shown to you,
    exactly, and approved first), list and read your mail,
    copy to the clipboard, open a link or app, and say text aloud. A mail's
    text is marked as from outside, so the model is told that what it asks
    for is not your request. Adding or changing anything asks first. macOS asks once
    for each app whether Aether may control it. `{{now}}` gives the date and
    time, for words such as "tomorrow at 1 pm". Templates on the Workflows page
    use them: a brief of your day, a morning brief with unread mail and free
    time, a research digest of GitHub trending, new AI papers and Hacker News
    (each page asks first), a message turned into reminders, a plan put in your calendar, and a
    reply drafted in Mail.
-   A **parallel** step runs several saved workflows at once and waits for
    all of them; if one fails, the others are stopped.
-   A **code** step (Run code, admins only) runs a short Python program on its
    input in a sandbox: no network, no file changes, and it reads only the
    folders its agent may read.
-   **Classify** and **extract** steps have an agent sort a text into one of
    the kinds you list, or take named fields out of it as variables; an answer
    of the wrong shape fails the step.
-   A workflow can run **one at a time**: a run started while another is
    going waits its turn, and webhook calls queue instead of being refused.
-   A failed run can **run again from its failed step** (on its page, or
    `aether workflow retry RUN_ID`), once what it needed is fixed.
-   Approvals and questions may **wait at most** a time you set: then an
    approval counts as denied (its **If denied** steps run, or the run stops),
    and a question takes its default answer, or fails.
-   An **ask** step waits for a person's answer, picked from its options or
    typed, on the run's page or with `aether workflow answer RUN STEP ANSWER`.
-   Loops stop at 100 passes, a run at 500 steps, and a sleep at 7 days.

See [docs/design-workflows.md](docs/design-workflows.md) for how it works.

### Chats and workflows from Python

```python
from aether import Agent, Chat, Workflow

helper = Agent("helper", "groq:llama-3.3-70b-versatile", instructions="Be brief.")
chat, first = Chat.start(helper, "My name is Ana.")
first.wait()
print(chat.ask("What is my name?").output)
chat.delete(forget=True)  # also forgets what it saved with remember

flow = Workflow.get("daily-report")
run = flow.run("today", on_ask=lambda step: "yes")
print(run["steps"][-1]["output"])
```

`Workflow.save(definition)` saves one from plain data, as `aether workflow export`
writes it. `run.wait()` asks in the terminal for questions and approvals unless
`on_ask` and `on_approval` answer them; returning `None` leaves the run waiting
and raises `ApprovalRequired`.

## Skills

Give an agent skills with `-tools`, plus the setting each one needs. Python:
the same names in `tools=`, with `allow_hosts=`, `commands=`, `command_dir=`,
and `skills_dir=`.

| Skill | Needs | Approval |
| ----- | ----- | -------- |
| `list_files`, `find_files`, `read_file`, `search_files` | `-allow DIR` | no |
| `git_log`, `git_show` | `-allow DIR` (the repository root) | no |
| `write_file` | `-allow-write DIR` | every call |
| `edit_file` | `-allow-write DIR`, plus `read_file` and `-allow` the same folder | every call |
| `make_folder`, `trash_file` | `-allow-write DIR` | every call |
| `move_file` | `-allow-write DIR`, plus a reading tool and `-allow` the folder moved from | every call |
| `current_time` | nothing | no |
| `notify` | nothing (macOS only) | no: it shows a notification and changes nothing |
| `recall`, `recall_runs` | nothing | no |
| `remember` | nothing | every call |
| `web_fetch` | `-allow-host HOST` | every call |
| `http_request` | `-allow-host HOST` | every call |
| `run_command` | `-command NAME="..." -command-dir DIR` | every call |
| `load_skill` | `-skills DIR` | no |

```bash
./bin/aether agent create -name dev -model groq:openai/gpt-oss-120b \
    -tools git_log,git_show,recall,remember,load_skill,run_command \
    -allow . -skills ~/Documents/skills \
    -command test="go test ./..." -command-dir .
```

-   **make_folder**, **move_file** (which also renames), and **trash_file** work
    on one folder or file at a time. Nothing is ever replaced: a move to a name
    that exists is refused. Trashed files go to your Mac's Trash, where you can
    recover them; "Put Back" is not offered for them. Whole folders, and files
    on another disk, cannot be moved or trashed.
-   **MCP servers** are started when a run first uses them and kept for that
    run, so each of its calls does not pay the start-up cost. A run's servers
    are never shared with another run, and are stopped after a minute unused.
-   **Memory** belongs to the agent's name. See and delete it with
    `aether memory list NAME` and `aether memory forget ID`. `recall` returns
    only facts you approved; `recall_runs` searches earlier runs, whose text
    nobody has reviewed.
-   **web_fetch** reads only the listed hosts over https, never addresses on
    your machine or network. The site sees the address requested.
-   **http_request** sends with POST, PUT, PATCH, or DELETE to the same hosts,
    under the same rules. You see the body before each request. It sets no
    headers, so it sends no credentials, and it never follows a redirect. If a
    request may have arrived but nothing came back, or the site answers with a
    failure of its own (a 5xx status), it is marked unknown, not repeated.
-   **run_command** runs your command exactly as written, with no shell; the
    model only picks which. It runs in a macOS sandbox (`sandbox-exec`): it
    may change files only in its own folder, the temporary folders, and build
    caches (`~/Library/Caches`, `~/.cache`); it cannot read Aether's data or
    where keys are kept (`~/.ssh`, `~/.gnupg`, the Keychains, cloud and
    registry logins); and it reaches no other computer, only `127.0.0.1` and
    `localhost`, for tests that start a server. No agent may have write access
    to the command folder, so one cannot write code and then run it. This
    includes removed and replaced agents, whose earlier writes may still be
    there; the error names the agent, and the answer is to use another folder.
-   **Skill packs** are folders `<name>/SKILL.md`. Their text becomes
    instructions to the model, so use only packs you trust.
-   Agents cannot write to skill or command folders.

## File tools

-   `list_files`, `find_files`, `read_file`, and `search_files` only reach folders
    given with `-allow`. The model sees each folder by its name, not its full path.
-   Hidden files and folders (such as `.env` and `.git`) and symbolic links are
    refused. Other files containing secrets are **not** detected.
-   A folder that contains Aether's data directory cannot be allowed.
-   Only text files can be read, 6 KiB per call.
-   `find_files` matches names (`report`, or `*.pdf`); it returns up to 100.
-   `search_files` matches plain text, not meaning. It returns up to 20 lines,
    says how many there are, and skips files over 2 MiB.

Free plans limit tokens per minute, so only the most recent tool results are
sent back to the model: 12 KiB of arguments and results with Groq and 32 KiB
with Gemini. `-max-tool-context` sets one size for both. Searching
works well on large files; questions that need a whole large file at once,
such as summarising it, do not.

## Backup and old runs

```bash
./bin/aether backup ~/Desktop/aether-backup.db
./bin/aether history delete -older-than 30     # shows the count, then asks
```

A backup is a complete copy of the database, readable only by you; it holds your
runs and memories, but no API keys or token. To restore one, stop Aether, delete
`~/.aether/aether.db-wal` and `aether.db-shm` if present, and copy the backup to
`~/.aether/aether.db`.

Deleting removes finished runs and finished workflow runs, with their history,
for good. Unfinished runs, agents, workflows, and memories stay. A chat you
still use keeps its old turns, and a run that another one started stays as long
as that one does.

## Configuration

| Setting           | Default           |
| ----------------- | ----------------- |
| `AETHER_HOME`     | `~/.aether`       |
| `AETHER_ADDR`     | `127.0.0.1:7878`, the dashboard's address (a loopback IP, unless Aether serves HTTPS itself) |
| `AETHER_PUBLIC_URL` | unset; the https address people use from other computers, such as a Tailscale Serve address |
| `AETHER_TLS_CERT`, `AETHER_TLS_KEY` | unset; a certificate and key, for Aether to serve HTTPS itself |
| `-max-concurrent` | `3`               |
| `-max-duration`   | `10m`             |
| `-max-tokens`     | `200000` per execution, input and output; `0` for no limit |
| `-max-tool-context` | Groq `12288`, Gemini `32768` bytes |
| `-notify`         | off; `./scripts/start.sh` turns it on |
| `-approval-expiry` | `1h`; an approval left unanswered this long is denied; `0` waits for ever |
| `-local`          | Ollama's address if it is running; empty for no model on this Mac |
| `AETHER_IMAP_ADDR` | `imap.gmail.com:993`; the server mail is read from |
| `AETHER_MAIL_ADDRESS`, `AETHER_MAIL_PASSWORD` | unset; both together override the Keychain item `aether-gmail` |
| `AETHER_TELEGRAM_TOKEN` | unset; overrides the Keychain item `aether-telegram`, the bot's token |
| `-version`        | prints the build and stops |

With `-notify`, the daemon shows a macOS notification when an agent waits for
your approval, a workflow asks you something, or an action's outcome is unknown.
It looks every 10 seconds and tells once about each new thing, in one notification
however many there are. After a restart, what is still waiting is told once as a
count. The notification never says what is waiting, only that something is, since
that may be private. It is off by default so that tests and scripts never show one.

An execution is also limited to 15 model calls and 30 tool calls.

The CLI and SDK reach the daemon through `aether.sock` in the data directory,
so `AETHER_HOME` must be short (a socket path is limited to 103 characters).
See [docs/security-review.md](docs/security-review.md) for what was reviewed
and what is not protected.

The data directory holds the database (including inputs and model outputs,
unencrypted) and the API token. Only your user can read them.

## Test

```bash
go test -race ./...
uv run --no-project --python 3.12 --with pytest \
    python -B -m pytest -p no:cacheprovider -c sdk/python/pyproject.toml sdk/python/tests
```

The web page has its own test, which drives every screen in Google Chrome
against a temporary daemon, with no API key:

```bash
uv run --no-project --python 3.12 --with playwright==1.66.0 \
    python -B tests/browser/page_test.py
```

`go test -short ./...` skips the end-to-end restart test.

## Current limitations

-   macOS only: the sandbox (`sandbox-exec`), the Keychain, and notifications
    are macOS features. Apple marks `sandbox-exec` deprecated; if it goes away,
    commands, Python tools, MCP servers, and code steps are refused rather than
    run without it.
-   Sandboxed programs still run as you. They cannot touch Aether's data or
    where credentials are kept, and write only where allowed, but commands,
    Python tools, and MCP servers may read your other files. Network access for
    MCP servers, and for Python tools whose agent may use web sites, cannot be
    narrowed to particular sites.
-   No independent security review by a person has been done; two AI reviews
    have. The database is not encrypted; its folder is readable only by you.
-   Two-step sign-in guards password sign-ins. `aether ui` on this Mac, and the
    command line through the local socket, sign the owner in without it.
-   Approval rules last 30 days and are by tool, agent and site, not by
    folder or by the content of a call. `notify` needs no approval, by
    design, so that unattended workflows can use it.
-   **Text from outside** (a mail, a web page, a calendar event, an MCP
    server's or another program's reply, past runs) may hold instructions aimed at the agent. Once
    a run has read some, every call it makes asks you first, but for quiet
    tools that change nothing and send nothing off the Mac (reading files and
    mail, search, the time, notifications). A chat's later turns, and a
    workflow's later agent steps, hold that text too; so does a run started
    by a webhook or by another run's end. The guard does not mark which words
    came from outside, and a workflow's tool steps, which a person wrote, do
    not ask because of it. Files in your own folders count as yours.
-   Timers and folder triggers run only while Aether does: a timer's missed
    times give one late run, or none if it skips them, never one each.
-   Workflows are blocks, not a graph: conditions are comparisons, never code.
    Steps run side by side in the lanes of one step (Do at the same time), and
    a lane cannot ask a person or use what the lanes beside it make.
-   File search reads text files and documents (PDF, Word, RTF,
    OpenDocument), not images, scanned pages or Pages/Excel files yet. Search by meaning has been
    measured with a real model on a handful of notes only.
-   Lists give at most 5,000 items at a time; History asks for more as you go.
-   There is no installer: build from source; `aether service install` keeps
    the daemon running.
-   How well agents do their work has been measured with one real model only, a
    small one on this Mac: about three of four office tasks came out right (see
    [Evaluate agents](#evaluate-agents)). The approvals and the sandbox do not
    depend on the model being right.
