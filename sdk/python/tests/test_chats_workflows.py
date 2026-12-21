"""Chats and workflows through the SDK, against a daemon with test models."""

import pytest

from aether import Agent, ApprovalRequired, Chat, ExecutionFailed, Workflow


def test_a_chat_remembers_earlier_turns(daemon):
    agent = Agent("rememberer", "fake:recall", client=daemon.client)
    chat, first = Chat.start(agent, "my name is Ana")
    assert first.wait(on_approval=None).output == "heard: my name is Ana"
    assert chat.ask("what is my name?", on_approval=None).output == "heard: my name is Ana | what is my name?"

    turns = chat.get()["turns"]
    assert [t["input"] for t in turns] == ["my name is Ana", "what is my name?"]
    assert [c["id"] for c in Chat.list(daemon.client, query="what is my")] == [chat.id]

    chat.update(title="Names", archived=True)
    assert Chat.list(daemon.client) == []
    assert [c["title"] for c in Chat.list(daemon.client, archived=True)] == ["Names"]
    assert chat.memories() == []
    chat.delete(forget=True)
    assert Chat.list(daemon.client, archived=True) == []


def test_a_workflow_runs_asks_and_approves(daemon):
    Agent("echoer", "fake:echo", client=daemon.client).register()
    flow = Workflow.save(
        {
            "name": "asker",
            "steps": [
                {"id": "task1", "type": "agent", "agent": "echoer", "input": "{{input}}"},
                {"id": "ask1", "type": "ask", "message": "Ship {{steps.task1.output}}?", "options": ["yes", "no"], "name": "answer"},
                {"id": "ok1", "type": "approval", "message": "Really?"},
                {"id": "task2", "type": "agent", "agent": "echoer", "input": "they said {{vars.answer}}"},
            ],
        },
        client=daemon.client,
    )
    assert Workflow.get("asker", daemon.client).id == flow.id

    asked, approved = [], []
    run = flow.run(
        "v2",
        on_ask=lambda step: asked.append(step["prompt"]) or "yes",
        on_approval=lambda a: approved.append(a["summary"]) or True,
        timeout=30,
    )
    assert run["state"] == "COMPLETED"
    assert asked == ["Ship echo: v2?"] and approved == ["Really?"]
    assert run["steps"][-1]["output"] == "echo: they said yes"
    assert [r["id"] for r in flow.runs()] == [run["id"]]

    # With no one to answer, it says what is waiting.
    with pytest.raises(ApprovalRequired, match="aether workflow answer"):
        flow.run("v3", on_ask=None, timeout=30)

    # A denied approval fails the run.
    with pytest.raises(ExecutionFailed):
        flow.run("v4", on_ask=lambda step: "no", on_approval=lambda a: False, timeout=30)


def test_only_a_failed_run_goes_again(daemon):
    from aether import AetherError
    Agent("echoer", "fake:echo", client=daemon.client).register()
    flow = Workflow.save({"name": "once", "steps": [{"id": "a", "type": "agent", "agent": "echoer", "input": "{{input}}"}]},
                         client=daemon.client)
    run = flow.start("x")
    run.wait(timeout=30)
    with pytest.raises(AetherError, match="only a failed run"):
        run.run_again()
