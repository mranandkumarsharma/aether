"""Workflows: steps of agents, tools, questions and approvals, run by the
daemon. A definition is plain data, as `aether workflow export` writes it."""

import sys
import time
import urllib.parse

from .agent import _clean, _forget_typed, ask_in_terminal
from .client import Client
from .errors import ApprovalRequired, ExecutionFailed, ExecutionTimeout, RecoveryRequired

_POLL_SECONDS = 0.2
_FINISHED = ("COMPLETED", "FAILED", "CANCELLED")


def _quote(value):
    return urllib.parse.quote(value, safe="")


def answer_in_terminal(step):
    """Shows an ask step's question and reads an answer. Returns None if no
    answer was given, which leaves the run waiting."""
    if not sys.stdin or not sys.stdin.isatty():
        return None
    print(f"\n--- the workflow asks ({_clean(step['id'])}) ---", file=sys.stderr)
    print(_clean(step.get("prompt", "")), file=sys.stderr)
    options = step.get("options") or []
    if options:
        print("Choose one of: " + ", ".join(_clean(o) for o in options), file=sys.stderr)
    if not _forget_typed():
        return None
    print("> ", end="", file=sys.stderr, flush=True)
    try:
        answer = sys.stdin.readline().strip()
    except (EOFError, KeyboardInterrupt):
        return None
    if not answer or (options and answer not in options):
        return None
    return answer


class WorkflowRun:
    """One run of a workflow."""

    def __init__(self, client, run_id):
        self._client = client
        self.id = run_id
        self._path = "/v1/workflow-runs/" + _quote(run_id)

    def get(self):
        """The run with its steps, as the daemon has it now."""
        return self._client.request("GET", self._path)

    def cancel(self):
        """Stops the run, and what it started."""
        return self._client.request("POST", self._path + "/cancel")

    def run_again(self):
        """Continues a failed run from the step it failed at, such as after
        fixing what that step needed. The steps before it are not run again."""
        return self._client.request("POST", self._path + "/retry")

    def answer(self, step_id, answer):
        """Answers an ask step."""
        return self._client.request("POST", self._path + "/answer", {"step": step_id, "answer": answer})

    def decide(self, step_id, approve):
        """Approves or denies an approval step."""
        return self._client.request(
            "POST", self._path + "/decision", {"step": step_id, "decision": "approve" if approve else "deny"}
        )

    def wait(self, timeout=600.0, on_approval=ask_in_terminal, on_ask=answer_in_terminal):
        """Waits for the run to finish and returns it.

        on_ask receives each waiting ask step and returns the answer, or None
        to leave it waiting, which raises ApprovalRequired. on_approval
        receives each approval, of an approval step or of a change an agent
        step wants to make, and returns True, False, or None likewise.
        """
        deadline = time.monotonic() + timeout
        while True:
            run = self.get()
            state = run["state"]
            if state == "COMPLETED":
                return run
            if state in ("FAILED", "CANCELLED"):
                raise ExecutionFailed(f"workflow run {self.id} {state}: {run.get('error', '')}", self.id)
            for step in run.get("steps", []):
                self._handle(step, on_approval, on_ask)
            if time.monotonic() >= deadline:
                raise ExecutionTimeout(f"workflow run {self.id} is still {state}", self.id)
            time.sleep(_POLL_SECONDS)

    def _handle(self, step, on_approval, on_ask):
        if step.get("execution_state") == "RECOVERY_REQUIRED":
            raise RecoveryRequired(
                f"the outcome of a change is unknown; run: aether execution inspect {step['execution_id']}", self.id
            )
        if step.get("state") == "WAITING_FOR_APPROVAL" and step.get("type") == "ask":
            answer = on_ask(step) if on_ask else None
            if not isinstance(answer, str):
                raise ApprovalRequired(
                    f"waiting for an answer; run: aether workflow answer {self.id} {step['id']} ANSWER", self.id, step
                )
            self.answer(step["id"], answer)
        elif step.get("state") == "WAITING_FOR_APPROVAL" and step.get("type") == "approval":
            asked = {"id": step["id"], "tool_name": "workflow step " + step["id"], "summary": step.get("prompt", "")}
            answer = on_approval(asked) if on_approval else None
            if answer is not True and answer is not False:
                raise ApprovalRequired(
                    f"waiting for approval; run: aether workflow approve {self.id} {step['id']} (or deny)", self.id, step
                )
            self.decide(step["id"], answer)
        elif step.get("execution_state") == "WAITING_FOR_APPROVAL" and step.get("execution_id"):
            path = "/v1/executions/" + _quote(step["execution_id"])
            for approval in self._client.request("GET", path + "/approvals")["approvals"]:
                if approval["state"] != "PENDING":
                    continue
                answer = on_approval(approval) if on_approval else None
                if answer is not True and answer is not False:
                    raise ApprovalRequired(
                        f"waiting for approval; run: aether approval approve {approval['id']} (or deny)", self.id, approval
                    )
                decision = "/v1/approvals/" + _quote(approval["id"]) + "/decision"
                self._client.request("POST", decision, {"decision": "approve" if answer else "deny"})


class Workflow:
    """A saved workflow, by name. Saving a changed definition makes a new
    version; runs keep the version they started with."""

    def __init__(self, client, definition):
        self._client = client
        self.definition = definition
        self.id = definition["id"]
        self.name = definition["name"]

    @classmethod
    def save(cls, definition, client=None):
        """Saves a definition, {name, steps, triggers?, params?, limits?}, and
        returns the workflow."""
        client = client or Client()
        return cls(client, client.request("PUT", "/v1/workflows", definition))

    @classmethod
    def list(cls, client=None):
        """Every workflow, at its latest version."""
        client = client or Client()
        return [cls(client, d) for d in client.request("GET", "/v1/workflows")["workflows"]]

    @classmethod
    def get(cls, name, client=None):
        """The workflow with that name, or None."""
        return next((w for w in cls.list(client) if w.name == name), None)

    def start(self, input=""):
        """Starts a run and returns it, not waited for."""
        made = self._client.request("POST", "/v1/workflows/" + _quote(self.id) + "/runs", {"input": input})
        return WorkflowRun(self._client, made["id"])

    def run(self, input="", timeout=600.0, on_approval=ask_in_terminal, on_ask=answer_in_terminal):
        """Starts a run and waits for it to finish; returns the finished run."""
        return self.start(input).wait(timeout=timeout, on_approval=on_approval, on_ask=on_ask)

    def runs(self, limit=None):
        """The runs of every version of this workflow, newest first."""
        query = {"workflow": self.name}
        if limit:
            query["limit"] = str(limit)
        return self._client.request("GET", "/v1/workflow-runs?" + urllib.parse.urlencode(query))["runs"]

    def delete(self):
        """Deletes the workflow; its runs are kept."""
        return self._client.request("DELETE", "/v1/workflows/" + _quote(self.id))
