# Python tool worker protocol, v1

How the daemon runs one custom tool call. The worker is
`sdk/python/aether/_worker.py`; the daemon side is `internal/worker`.

## Process

One process per call:

    <python> -I -B <sdk_path>/aether/_worker.py

-   Its own process group, killed when the call ends or times out, together
    with any children.
-   Working directory: the tool file's folder.
-   Environment: only `PATH`, `HOME`, `LANG`, `LC_ALL`, `TMPDIR` and
    `AETHER_IN_WORKER=1`.
-   stdout and stderr are discarded.
-   At most 5 at once. CPU time is limited to the tool's timeout. Memory is
    not limited: macOS does not enforce it.

## Request

One JSON line on stdin. stdin then stays open: the worker exits if it closes,
which happens if the daemon dies.

`protocol`, `invocation_id`, `tool`, `arguments`, `module`, `module_hash`,
`sdk_path`, `max_output`, `cpu_seconds`.

The worker runs `module` only if its SHA-256 equals `module_hash`.

## Replies

JSON lines on file descriptor 3:

| Line | Meaning |
| ---- | ------- |
| `{"event":"started"}` | The function is about to be called. |
| `{"outcome":"ok","output":...}` | It returned. Non-strings are JSON. |
| `{"outcome":"failed","error":...}` | Nothing changed (`ToolError`, or it never ran). |
| `{"outcome":"error","error":...}` | It raised something else. |

## Outcomes

For a tool that is not read-only, an `error`, a timeout, or an exit without a
result **after** `started` is `UNKNOWN`: it is not retried, and a person
reconciles it. Everything else that is not `ok` is `FAILED`.

## Security

A worker is not a sandbox. It runs as the user and can do whatever the user
can, including reading Aether's data directory.
