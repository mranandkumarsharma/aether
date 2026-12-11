# Aether

A model-agnostic runtime for AI agents. See [docs/product.md](docs/product.md)
and [docs/architecture.md](docs/architecture.md).

**Status:** step 4. Agents can use Groq or Gemini models, read files, and
write files with your approval.

## Requirements

Go 1.27 or later, on macOS or Linux.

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

On Linux, or to override the Keychain, set `GROQ_API_KEY` for the daemon.

Create an agent that may read one folder, then ask it something:

```bash
./bin/aether agent create -name reader -model groq:openai/gpt-oss-120b \
    -tools list_files,read_file,search_files -allow ./examples/notes
./bin/aether run reader "What is the code word?"
```

**Your input, the file names and the file contents the agent reads are sent to
Groq.** Allow only folders you are willing to share.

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
| `AETHER_ADDR`     | `127.0.0.1:7878` (loopback IPs only) |
| `-max-concurrent` | `3`               |
| `-max-duration`   | `10m`             |

An execution is also limited to 15 model calls and 30 tool calls.

The data directory holds the database (including inputs and model outputs,
unencrypted) and the API token. Only your user can read them.

## Test

```bash
go test -race ./...
```

`go test -short ./...` skips the end-to-end restart test.

## Current limitations

-   Each execution starts a new session; earlier runs are not carried over.
-   Model replies arrive whole; only execution events are streamed.
-   `run` still polls; use `execution watch` to follow events.
-   No tool can delete files or run commands.
-   Approvals do not expire.
-   Agents cannot be updated or deleted, and history is never pruned.
-   The agent list and the execution queue are not paginated or capped.
