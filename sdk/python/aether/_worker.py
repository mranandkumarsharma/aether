"""Runs one tool call for the Aether daemon. See contracts/worker.md.

Run as a script by the daemon; it is not part of the public API.
"""

import hashlib
import json
import os
import signal
import sys
import threading
import types

RESULT_FD = 3
MODULE_NAME = "aether_user_tools"


def _watch(lifeline):
    """Kills this process group if the daemon goes away."""
    while os.read(lifeline, 4096):
        pass
    os.killpg(0, signal.SIGKILL)


def _limit(cpu_seconds):
    import resource

    resource.setrlimit(resource.RLIMIT_CPU, (cpu_seconds, cpu_seconds + 1))
    # macOS does not enforce an address-space limit.
    if sys.platform.startswith("linux"):
        resource.setrlimit(resource.RLIMIT_AS, (2 << 30, 2 << 30))


def _load(path, expected_hash):
    with open(path, "rb") as handle:
        source = handle.read()
    if "sha256:" + hashlib.sha256(source).hexdigest() != expected_hash:
        raise RuntimeError("the tool file changed since the agent was registered; register it again")
    # Appended, so a file beside the tool cannot shadow the standard library.
    sys.path.append(os.path.dirname(path))
    module = types.ModuleType(MODULE_NAME)
    module.__file__ = path
    sys.modules[MODULE_NAME] = module
    # Executes exactly the bytes that were checked.
    exec(compile(source, path, "exec"), module.__dict__)
    return module


def _find(module, name):
    for value in list(vars(module).values()):
        spec = getattr(value, "__aether_tool__", None)
        if spec is not None and spec["name"] == name:
            return value
    raise RuntimeError(f"the tool file does not define a tool named {name!r}")


def main():
    results = os.fdopen(RESULT_FD, "w", encoding="utf-8")
    os.set_inheritable(RESULT_FD, False)

    def send(message):
        results.write(json.dumps(message) + "\n")
        results.flush()

    request = json.loads(sys.stdin.buffer.readline())
    # The tool gets an empty stdin; the daemon's pipe is kept for the watchdog.
    lifeline = os.dup(0)
    empty = os.open(os.devnull, os.O_RDONLY)
    os.dup2(empty, 0)
    os.close(empty)
    threading.Thread(target=_watch, args=(lifeline,), daemon=True).start()

    try:
        sys.path.append(request["sdk_path"])
        from aether import ToolError

        if request["protocol"] != 1:
            raise RuntimeError("unsupported worker protocol version")
        _limit(request["cpu_seconds"])
        function = _find(_load(request["module"], request["module_hash"]), request["tool"])
    except BaseException as error:  # Nothing has run yet.
        send({"outcome": "failed", "error": f"could not load the tool: {error}"[:2000]})
        return

    send({"event": "started"})
    try:
        value = function(**request["arguments"])
        output = value if isinstance(value, str) else json.dumps(value)
        output = output.encode("utf-8", "replace")[: request["max_output"]].decode("utf-8", "ignore")
        send({"outcome": "ok", "output": output})
    except ToolError as error:
        send({"outcome": "failed", "error": str(error)[:2000]})
    except BaseException as error:
        send({"outcome": "error", "error": f"{type(error).__name__}: {error}"[:2000]})


if __name__ == "__main__":
    main()
    # Threads the tool left running must not keep the process alive.
    os._exit(0)
