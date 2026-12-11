# Aether

![CI](https://github.com/mranandkumarsharma/aether/actions/workflows/ci.yml/badge.svg)

A model-agnostic runtime for AI agents. See [docs/product.md](docs/product.md)
and [docs/architecture.md](docs/architecture.md).

**Status:** the MVP steps are built. Agents can use Groq or Gemini models,
read files, write files with your approval, use MCP tools, run workflows, and call your own Python
functions. It is not yet production ready; see the limitations below.

## Try everything in the browser

```bash
./scripts/demo.sh
```

This builds Aether, starts it, creates a demo agent for each feature, and opens
the dashboard with example requests to click. It needs a Groq key (see below).
Agents only touch made-up files in `~/aether-demo`. For MCP it downloads the
official filesystem server there; `--no-mcp` skips that.

## Requirements

macOS only, with Go 1.27 or later. The Python SDK needs Python
3.11 or later and has no dependencies.

## Run

```bash
go build -o bin/ ./cmd/...
./bin/aetherd
```

In a second terminal:

```bash
./bin/aether agent create -name demo -model fake:echo
./bin/aether run demo "hello"
./bin/aether execution inspect <execution-id>
```

`run` prints the execution ID first.

To try recovery, create an agent with `-model fake:sleep-20s`, run it, stop the
daemon while it waits, and start the daemon again. Then inspect the execution.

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
    -tools list_files,read_file,search_files -allow ./examples/notes
./bin/aether run reader "What is the code word?"
```

**Your input, the file names and the file contents the agent reads are sent to
Groq.** Allow only folders you are willing to share.

## Your own tools in Python

With `aetherd` running, from the repository root:

```bash
PYTHONPATH=sdk/python python3.12 examples/python/notes_assistant.py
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

## Use Gemini

Store the key the same way, under `aether-gemini`, or set `GEMINI_API_KEY` for
the daemon:

```bash
security add-generic-password -U -a "$USER" -s aether-gemini -w
```

Then use a Gemini model; nothing else about the agent changes:

```bash
./bin/aether agent create -name gem -model gemini:gemini-3.5-flash-lite \
    -tools list_files,read_file,search_files -allow ./examples/notes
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
    -allow ./examples/notes -allow-write ./examples/drafts
./bin/aether run writer "Summarise notes/project.md into drafts/summary.txt"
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
-   `write_file` replaces whole text files up to 12 KiB. It cannot delete,
    create folders, change executable or hidden files, or replace files over
    16 KiB.
-   Time spent waiting for you does not count against `-max-duration`.

### If the outcome of a write is unknown

If the daemon stops during a write, Aether does not retry. The execution waits
in `RECOVERY_REQUIRED`:

```bash
./bin/aether execution inspect <execution-id>   # shows what the file looks like
./bin/aether tool resolve <invocation-id> succeeded   # or: failed
```

A crash can leave a hidden `.aether-tool_…` temporary file in the folder.

## Dashboard

```bash
./bin/aether ui
```

Opens a local web page where you can start runs, follow them, approve or deny
changes, resolve unknown outcomes, and see what each agent may do. It cannot
create agents or grant access; use the command line for that. The browser stays
signed in until the tab closes, for at most 12 hours, or until the daemon
restarts.

`./bin/aether ui -admin` also shows a **Create** tab for agents, workflows, and
MCP servers. Anyone holding that session can run programs as you, so use it
only on your own machine. `scripts/demo.sh` opens the page this way.

## MCP servers

Agents can use tools from [MCP](https://modelcontextprotocol.io) servers that
run on your Mac. For example, the official filesystem server (needs Node.js):

```bash
./bin/aether mcp add files -read-only read_text_file -- \
    npx -y @modelcontextprotocol/server-filesystem "$PWD/examples/notes"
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
-   **A server is not sandboxed and ignores Aether's folder rules.** It can do
    whatever your account can. Add only servers you trust.
-   What a server returns, including local paths, is sent to the model
    provider.
-   stdio servers only: no remote servers, OAuth, resources, or prompts.

## Workflows

A workflow is a fixed list of steps. `agent` steps run an agent; `approval`
steps wait for you. A step may use `{{input}}` and the output of an earlier
agent step, as `{{steps.ID.output}}`. See `examples/workflows/summary.json`.

```bash
./bin/aether agent create -name searcher -model groq:openai/gpt-oss-120b \
    -tools list_files,read_file,search_files -allow ./examples/notes
./bin/aether agent create -name writer -model groq:openai/gpt-oss-120b \
    -tools write_file -allow-write ./examples/drafts
./bin/aether workflow add examples/workflows/summary.json
./bin/aether workflow run summary "the launch"
```

-   Each agent step is an ordinary run, with its own approvals and history.
-   A run uses the agent and workflow versions current when it started.
-   A failed step fails the run. Steps are never retried automatically.
-   An earlier step's output is untrusted text. Put an approval step before a
    step that writes.
-   No branching, loops, parallel steps, or schedules.

## Skills

Give an agent skills with `-tools`, plus the setting each one needs. Python:
the same names in `tools=`, with `allow_hosts=`, `commands=`, `command_dir=`,
and `skills_dir=`.

| Skill | Needs | Approval |
| ----- | ----- | -------- |
| `list_files`, `read_file`, `search_files` | `-allow DIR` | no |
| `git_log`, `git_show` | `-allow DIR` (the repository root) | no |
| `write_file` | `-allow-write DIR` | every call |
| `edit_file` | `-allow-write DIR`, plus `read_file` and `-allow` the same folder | every call |
| `recall`, `recall_runs` | nothing | no |
| `remember` | nothing | every call |
| `web_fetch` | `-allow-host HOST` | every call |
| `run_command` | `-command NAME="..." -command-dir DIR` | every call |
| `load_skill` | `-skills DIR` | no |

```bash
./bin/aether agent create -name dev -model groq:openai/gpt-oss-120b \
    -tools git_log,git_show,recall,remember,load_skill,run_command \
    -allow . -skills ./examples/skills \
    -command test="go test ./..." -command-dir .
```

-   **Memory** belongs to the agent's name. See and delete it with
    `aether memory list NAME` and `aether memory forget ID`. `recall` returns
    only facts you approved; `recall_runs` searches earlier runs, whose text
    nobody has reviewed.
-   **web_fetch** reads only the listed hosts over https, never addresses on
    your machine or network. The site sees the address requested.
-   **run_command** runs your command exactly as written, with no shell; the
    model only picks which. It is not sandboxed. No agent may have write access
    to the command folder, so one cannot write code and then run it.
-   **Skill packs** are folders `<name>/SKILL.md`. Their text becomes
    instructions to the model, so use only packs you trust.
-   Agents cannot write to skill or command folders.

## File tools

-   `list_files`, `read_file`, and `search_files` only reach folders given with `-allow`. The
    model sees each folder by its name, not its full path.
-   Hidden files and folders (such as `.env` and `.git`) and symbolic links are
    refused. Other files containing secrets are **not** detected.
-   A folder that contains Aether's data directory cannot be allowed.
-   Only text files can be read, 6 KiB per call.
-   `search_files` matches plain text, not meaning. It returns up to 20 lines and
    skips files over 2 MiB.

Free plans limit tokens per minute, so only the most recent tool results
(12 KiB, set with `-max-tool-context`) are sent back to the model. Searching
works well on large files; questions that need a whole large file at once,
such as summarising it, do not.

## Fake models

| Model              | Behaviour                    |
| ------------------ | ---------------------------- |
| `fake:echo`        | Replies with the input       |
| `fake:sleep-<dur>` | Waits (e.g. `10s`), then echoes |
| `fake:fail`        | Fails the request            |

## Configuration

| Setting           | Default           |
| ----------------- | ----------------- |
| `AETHER_HOME`     | `~/.aether`       |
| `AETHER_ADDR`     | `127.0.0.1:7878`, the dashboard's address (loopback IPs only) |
| `-max-concurrent` | `3`               |
| `-max-duration`   | `10m`             |
| `-max-tool-context` | `12288` bytes   |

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

`go test -short ./...` skips the end-to-end restart test.

## Current limitations

-   Each execution starts a new session; earlier runs are not carried over.
-   Model replies arrive whole; only execution events are streamed.
-   `run` still polls; use `execution watch` to follow events.
-   No built-in tool can delete files or run commands you did not write.
-   macOS only. Not security reviewed, there is no installer, and the database
    is not encrypted.
-   Approvals do not expire.
-   Agents cannot be updated or deleted, and history is never pruned.
-   The agent list and the execution queue are not paginated or capped.
