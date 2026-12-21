"""End to end: SDK, daemon, and worker processes."""

import json
import os
import time

import pytest

from aether import (
    AetherError,
    Agent,
    ApprovalRequired,
    ExecutionFailed,
    RecoveryRequired,
)

PRELUDE = """
import os, pathlib, time
from aether import ToolError, tool

HERE = pathlib.Path(__file__).parent

def note(name, text="x"):
    with open(HERE / name, "a") as handle:
        handle.write(text)
"""


def yes(_):
    return True


def agent_for(daemon, function, name="a"):
    return Agent(name, f"fake:call-{function.__name__}", tools=[function], client=daemon.client)


def effects(mod, name="effects"):
    path = mod.HERE / name
    return path.read_text() if path.exists() else ""


def wait_for(check, what):
    deadline = time.monotonic() + 20
    while not check():
        assert time.monotonic() < deadline, f"timed out waiting for {what}"
        time.sleep(0.05)


def test_read_only_tool_runs_without_approval(daemon, module):
    mod = module(
        PRELUDE
        + """
@tool(read_only=True)
def add(a: int, b: int = 2):
    '''Add two numbers.'''
    print("printing must not break the protocol")
    os.write(1, b"nor must this")
    return {"sum": a + b, "key": os.environ.get("GROQ_API_KEY"), "stdin": os.read(0, 10).decode()}
"""
    )
    result = agent_for(daemon, mod.add).run('{"a": 1}', on_approval=None)
    # The daemon's own variables, which hold keys, are not inherited.
    assert json.loads(result.output) == {"sum": 3, "key": None, "stdin": ""}


def test_side_effect_needs_approval(daemon, module):
    mod = module(
        PRELUDE
        + """
@tool
def send(text: str):
    '''Send a message.'''
    note("effects", text)
    return "sent"
"""
    )
    agent = agent_for(daemon, mod.send)

    execution = agent.start('{"text": "hi"}')
    with pytest.raises(ApprovalRequired) as waiting:
        execution.wait(on_approval=None)
    assert '"text": "hi"' in waiting.value.approval["summary"]
    assert effects(mod) == ""
    # Anything that is not a boolean decides nothing.
    with pytest.raises(ApprovalRequired):
        execution.wait(on_approval=lambda _: "yes please")

    assert execution.wait(on_approval=yes).output == "sent"
    assert effects(mod) == "hi"

    denied = agent.start('{"text": "no"}')
    assert "did not approve" in denied.wait(on_approval=lambda _: False).output
    assert effects(mod) == "hi"
    assert [c["state"] for c in denied.tool_calls()] == ["DENIED"]
    assert "execution.completed" in [e["type"] for e in denied.events()]


def test_reported_failure_and_unexpected_error(daemon, module):
    mod = module(
        PRELUDE
        + """
@tool
def flaky(mode: str):
    '''Fail in a chosen way.'''
    if mode == "clean":
        raise ToolError("nothing was sent")
    note("effects")
    raise RuntimeError("connection dropped")
"""
    )
    agent = agent_for(daemon, mod.flaky)

    clean = agent.run('{"mode": "clean"}', on_approval=yes)
    assert clean.output == "error: nothing was sent"

    # An unexpected error may have happened after the effect.
    dirty = agent.start('{"mode": "dirty"}')
    with pytest.raises(RecoveryRequired):
        dirty.wait(on_approval=yes)
    call = dirty.tool_calls()[0]
    assert call["state"] == "UNKNOWN" and "connection dropped" in call["error"]
    daemon.client.request("POST", f"/v1/tool-invocations/{call['id']}/reconcile", {"outcome": "succeeded"})
    assert "confirmed" in dirty.wait(on_approval=None).output
    assert effects(mod) == "x"


def test_timeout_kills_the_process_and_its_children(daemon, module):
    mod = module(
        PRELUDE
        + """
import subprocess

@tool(read_only=True, timeout=1)
def hang(x: str):
    '''Never returns.'''
    child = subprocess.Popen(["sleep", "60"])
    note("pids", f"{os.getpid()} {child.pid}")
    time.sleep(60)
"""
    )
    started = time.monotonic()
    result = agent_for(daemon, mod.hang).run('{"x": ""}', on_approval=None)
    assert "ran out of time" in result.output
    assert time.monotonic() - started < 15
    for pid in map(int, effects(mod, "pids").split()):
        wait_for(lambda: not alive(pid), f"process {pid} to be killed")


def alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    return True


def test_changed_code_does_not_run(daemon, module):
    source = PRELUDE + """
@tool
def act(x: str):
    '''Act.'''
    note("effects", "old")
    return "old"
"""
    mod = module(source)
    agent = agent_for(daemon, mod.act)
    execution = agent.start('{"x": ""}')
    with pytest.raises(ApprovalRequired):
        execution.wait(on_approval=None)

    path = mod.HERE / os.path.basename(mod.__file__)
    path.write_text(path.read_text().replace('"old"', '"new"'))
    assert "changed" in execution.wait(on_approval=yes).output
    assert effects(mod) == ""

    # Registering again makes a new version that runs the new code.
    first = agent._id
    again = agent_for(daemon, module(path.read_text(), path).act)
    assert again.run('{"x": ""}', on_approval=yes).output == "new"
    assert again._id != first
    assert agent_for(daemon, module(path.read_text(), path).act).register() == again._id
    listed = daemon.client.request("GET", "/v1/agents")["agents"]
    assert [(a["name"], a["version"]) for a in listed] == [("a", 2)]


def test_no_agent_may_write_where_tool_code_lives(daemon, module, tmp_path):
    mod = module(
        PRELUDE
        + """
@tool
def act(x: str):
    '''Act.'''
"""
    )
    code = str(mod.HERE)

    def writer(name, folder):
        return Agent(name, "fake:echo", tools=["write_file"], allow_write=[folder], client=daemon.client)

    inside = mod.HERE / "sub"
    inside.mkdir()
    for folder in (code, str(inside)):
        with pytest.raises(AetherError, match="overlaps tool code"):
            Agent("self", "fake:echo", tools=[mod.act, "write_file"], allow_write=[folder], client=daemon.client).register()
    agent_for(daemon, mod.act).register()
    with pytest.raises(AetherError, match="overlaps tool code"):
        writer("later", code).register()

    # The other order: write access first, then tools in that folder.
    open_folder = tmp_path / "open"
    open_folder.mkdir()
    writer("first", str(open_folder)).register()
    late = module(mod.HERE.joinpath(os.path.basename(mod.__file__)).read_text(), open_folder / "late.py")
    with pytest.raises(AetherError, match="overlaps tool code"):
        agent_for(daemon, late.act, name="late").register()


def test_unguarded_script_is_explained(daemon, module):
    mod = module(
        PRELUDE
        + """
@tool(read_only=True)
def act(x: str):
    '''Act.'''

if os.environ.get("AETHER_IN_WORKER"):
    from aether import Agent
    Agent("x", "fake:echo").register()
"""
    )
    result = agent_for(daemon, mod.act).run('{"x": ""}', on_approval=None)
    assert "__main__" in result.output


SLOW = PRELUDE + """
@tool
def change(x: str):
    '''Change something slowly.'''
    note("pids", str(os.getpid()))
    time.sleep(30)
    note("effects")

@tool(read_only=True)
def look(x: str):
    '''Look slowly the first time.'''
    first = not (HERE / "looked").exists()
    note("looked")
    if first:
        time.sleep(30)
    return "seen"
"""


def test_daemon_killed_during_a_change_is_never_retried(daemon, module):
    mod = module(SLOW)
    execution = agent_for(daemon, mod.change).start('{"x": ""}')
    with pytest.raises(ApprovalRequired) as waiting:
        execution.wait(on_approval=None)
    execution.decide(waiting.value.approval["id"], True)
    wait_for(lambda: effects(mod, "pids"), "the tool to start")
    worker = int(effects(mod, "pids"))

    daemon.kill()
    # The worker notices that the daemon is gone and exits.
    wait_for(lambda: not alive(worker), "the orphaned worker to exit")
    daemon.start()

    with pytest.raises(RecoveryRequired):
        execution.wait(on_approval=yes)
    assert execution.tool_calls()[0]["state"] == "UNKNOWN"
    assert effects(mod, "pids") == str(worker), "the tool ran again"
    assert effects(mod) == ""


def test_daemon_killed_during_a_read_repeats_it(daemon, module):
    mod = module(SLOW)
    execution = agent_for(daemon, mod.look).start('{"x": ""}')
    wait_for(lambda: effects(mod, "looked"), "the tool to start")
    daemon.kill()
    daemon.start()
    assert execution.wait(on_approval=None).output == "seen"
    assert effects(mod, "looked") == "xx"


def test_failed_execution_raises(daemon):
    with pytest.raises(ExecutionFailed, match="requested failure"):
        Agent("f", "fake:fail", client=daemon.client).run("x")


def test_a_python_tool_is_sandboxed(daemon, module):
    mod = module(
        PRELUDE
        + """
import socket

@tool(read_only=True)
def probe(folder: str):
    '''Try what a tool may not do.'''
    out = {}
    try:
        names = os.listdir(folder)
        out["aether"] = "read " + ",".join(names)
    except OSError as error:
        out["aether"] = type(error).__name__
    try:
        socket.create_connection(("1.1.1.1", 443), timeout=3).close()
        out["network"] = "reached"
    except OSError as error:
        out["network"] = "refused" if "not permitted" in str(error) else "other: " + str(error)
    return out
"""
    )
    got = json.loads(agent_for(daemon, mod.probe).run(json.dumps({"folder": str(daemon.home)}), on_approval=None).output)
    # Aether's data folder cannot even be listed, and no other computer is reached.
    assert got == {"aether": "PermissionError", "network": "refused"}, got
