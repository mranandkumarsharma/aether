"""Agents and executions."""

import dataclasses
import inspect
import os
import pathlib
import shutil
import sys
import termios
import time
import urllib.parse

from .client import Client
from .errors import (
    AetherError,
    ApprovalRequired,
    ExecutionFailed,
    ExecutionTimeout,
    RecoveryRequired,
)

BUILTIN_TOOLS = (
    "list_files",
    "find_files",
    "read_file",
    "search_files",
    "search_index",
    "write_file",
    "edit_file",
    "make_folder",
    "move_file",
    "trash_file",
    "git_log",
    "git_show",
    "recall",
    "recall_runs",
    "remember",
    "web_fetch",
    "http_request",
    "run_command",
    "run_python",
    "load_skill",
    "current_time",
    "notify",
    "mail_list",
    "mail_read",
    "mail_draft",
    "mail_send",
    "reminders_add",
    "reminders_list",
    "calendar_add",
    "calendar_list",
    "calendar_update",
    "calendar_delete",
    "calendar_free",
    "notes_add",
    "clipboard_copy",
    "open_link",
    "speak",
)
_SDK_PATH = str(pathlib.Path(__file__).resolve().parent.parent)
_POLL_SECONDS = 0.2


@dataclasses.dataclass(frozen=True)
class Result:
    output: str
    execution_id: str


def _clean(text):
    """Shows characters that could drive the terminal or disguise the text."""
    return "".join(c if c in "\n\t" or c.isprintable() else f"\\u{{{ord(c):04X}}}" for c in text)


def _forget_typed():
    """Anything typed before a question was shown does not answer it."""
    try:
        termios.tcflush(sys.stdin, termios.TCIFLUSH)
    except (termios.error, OSError, ValueError):
        return False
    return True


def ask_in_terminal(approval):
    """Shows a change and asks. Returns None if no clear answer was given."""
    if not sys.stdin or not sys.stdin.isatty():
        return None
    print(f"\n--- {_clean(approval['tool_name'])} wants approval ---", file=sys.stderr)
    print(_clean(approval["summary"]), file=sys.stderr)
    if not _forget_typed():
        return None
    print("---\nApprove this change? [y/n] ", end="", file=sys.stderr, flush=True)
    try:
        answer = sys.stdin.readline().strip().lower()
    except (EOFError, KeyboardInterrupt):
        return None
    return {"y": True, "yes": True, "n": False, "no": False}.get(answer)


class Execution:
    """One run of an agent."""

    def __init__(self, client, execution_id):
        self._client = client
        self.id = execution_id
        self._path = "/v1/executions/" + urllib.parse.quote(execution_id, safe="")

    def get(self):
        return self._client.request("GET", self._path)

    def cancel(self):
        return self._client.request("POST", self._path + "/cancel")

    def events(self, after=0):
        return self._client.events(self.id, after)

    def tool_calls(self):
        return self._client.request("GET", self._path + "/tool-invocations")["tool_invocations"]

    def approvals(self):
        return self._client.request("GET", self._path + "/approvals")["approvals"]

    def decide(self, approval_id, approve):
        path = "/v1/approvals/" + urllib.parse.quote(approval_id, safe="") + "/decision"
        return self._client.request("POST", path, {"decision": "approve" if approve else "deny"})

    def wait(self, timeout=600.0, on_approval=ask_in_terminal):
        """Waits for the result.

        on_approval receives each pending approval and returns True, False, or
        None to leave it pending, which raises ApprovalRequired.
        """
        deadline = time.monotonic() + timeout
        while True:
            execution = self.get()
            state = execution["state"]
            if state == "COMPLETED":
                return Result(execution.get("output", ""), self.id)
            if state in ("FAILED", "CANCELLED"):
                raise ExecutionFailed(f"execution {self.id} {state}: {execution.get('error', '')}", self.id)
            if state == "RECOVERY_REQUIRED":
                raise RecoveryRequired(
                    f"the outcome of a change is unknown; run: aether execution inspect {self.id}", self.id
                )
            if state == "WAITING_FOR_APPROVAL":
                for approval in self.approvals():
                    if approval["state"] != "PENDING":
                        continue
                    answer = on_approval(approval) if on_approval else None
                    # Only a real boolean decides anything.
                    if answer is not True and answer is not False:
                        raise ApprovalRequired(
                            f"waiting for approval; run: aether approval approve {approval['id']} (or deny)",
                            self.id,
                            approval,
                        )
                    self.decide(approval["id"], answer)
            if time.monotonic() >= deadline:
                raise ExecutionTimeout(f"execution {self.id} is still {state}", self.id)
            time.sleep(_POLL_SECONDS)


class Agent:
    """An agent definition. It is registered with the daemon on first use.

    tools mixes functions decorated with @tool and built-in tool names. The
    daemon runs a decorated function in its own process, from the file that
    defines it, so scripts that define tools must guard their entry point with
    `if __name__ == "__main__":`.
    """

    def __init__(
        self,
        name,
        model,
        tools=(),
        instructions="",
        allow=(),
        allow_write=(),
        allow_hosts=(),
        commands=None,
        command_dir=None,
        skills_dir=None,
        mcp=(),
        client=None,
    ):
        """commands maps a name to a list such as ["go", "test", "./..."]."""
        self.name = name
        self.model = model
        self.instructions = instructions
        self._client = client
        self._allow = [os.path.abspath(p) for p in allow]
        self._allow_write = [os.path.abspath(p) for p in allow_write]
        self._options = {}
        if allow_hosts:
            self._options["allowed_hosts"] = list(allow_hosts)
        if commands:
            resolved = []
            for command_name, argv in commands.items():
                program = shutil.which(argv[0])
                if not program:
                    raise ValueError(f"command {command_name!r}: {argv[0]!r} was not found")
                resolved.append({"name": command_name, "argv": [os.path.abspath(program), *argv[1:]]})
            self._options["commands"] = resolved
        if command_dir:
            self._options["command_dir"] = os.path.abspath(command_dir)
        if skills_dir:
            self._options["skills_dir"] = os.path.abspath(skills_dir)
        if mcp:
            # "server/tool" names; add servers with `aether mcp add`.
            self._options["mcp_tools"] = list(mcp)
        self._builtins = []
        self._functions = []
        for item in tools:
            if isinstance(item, str):
                if item not in BUILTIN_TOOLS:
                    raise ValueError(f"unknown built-in tool {item!r}")
                self._builtins.append(item)
            elif hasattr(item, "__aether_tool__"):
                self._functions.append(item)
            else:
                raise TypeError("tools must be built-in names or functions decorated with @tool")
        self._id = None

    def definition(self):
        python_tools = []
        for function in self._functions:
            source = inspect.getsourcefile(function)
            if not source or not os.path.isfile(source):
                raise AetherError(f"tool {function.__name__!r} must be defined in a .py file")
            python_tools.append(
                dict(
                    function.__aether_tool__,
                    module=os.path.realpath(source),
                    python=sys.executable,
                    sdk_path=_SDK_PATH,
                )
            )
        return {
            "name": self.name,
            "model": self.model,
            "instructions": self.instructions,
            "tools": self._builtins,
            "allowed_paths": self._allow,
            "write_paths": self._allow_write,
            "python_tools": python_tools,
            **self._options,
        }

    def register(self):
        """Creates the agent, or a new version of it if anything changed."""
        if os.environ.get("AETHER_IN_WORKER"):
            raise AetherError(
                "an agent was run while loading a tool; put that code under `if __name__ == \"__main__\":`"
            )
        self._client = self._client or Client()
        self._id = self._client.request("PUT", "/v1/agents", self.definition())["id"]
        return self._id

    def start(self, input):
        """Starts an execution and returns without waiting for it."""
        agent_id = self._id or self.register()
        path = "/v1/agents/" + urllib.parse.quote(agent_id, safe="") + "/executions"
        return Execution(self._client, self._client.request("POST", path, {"input": input})["id"])

    def run(self, input, timeout=600.0, on_approval=ask_in_terminal):
        """Starts an execution and waits for its result."""
        return self.start(input).wait(timeout=timeout, on_approval=on_approval)
