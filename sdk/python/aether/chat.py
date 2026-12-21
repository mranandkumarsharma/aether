"""Chats: a conversation with an agent, turn by turn, kept by the daemon."""

import urllib.parse

from .agent import Agent, Execution, ask_in_terminal
from .client import Client


def _quote(value):
    return urllib.parse.quote(value, safe="")


def _agent_id(agent):
    """An Agent is registered if need be; a string is taken as an agent's ID."""
    if isinstance(agent, Agent):
        return agent._id or agent.register()
    return agent


class Chat:
    """One chat. Each message is a turn: a run of the agent that hears what
    was said before. A chat may have a model and notes of its own; the agent
    itself does not change."""

    def __init__(self, client, chat_id):
        self._client = client
        self.id = chat_id
        self._path = "/v1/chats/" + _quote(chat_id)

    @classmethod
    def start(cls, agent, message, *, model=None, notes=None, client=None):
        """Starts a chat with its first message, and returns the chat and that
        turn, which is not waited for."""
        if isinstance(agent, Agent):
            client = client or agent._client
        client = client or Client()
        body = {"agent_id": _agent_id(agent), "message": message}
        if model:
            body["model"] = model
        if notes:
            body["notes"] = notes
        made = client.request("POST", "/v1/chats", body)
        return cls(client, made["chat"]["id"]), Execution(client, made["turn"]["id"])

    @classmethod
    def list(cls, client=None, *, query=None, archived=False, limit=None):
        """The chats, most recently used first. query finds those whose title
        or any message has the words; archived lists only the archived ones."""
        client = client or Client()
        params = {}
        if query:
            params["q"] = query
        if archived:
            params["archived"] = "true"
        if limit:
            params["limit"] = str(limit)
        path = "/v1/chats" + ("?" + urllib.parse.urlencode(params) if params else "")
        return client.request("GET", path)["chats"]

    def get(self):
        """The chat's settings and its turns, oldest first."""
        return self._client.request("GET", self._path)

    def send(self, message):
        """Sends the next message and returns its turn, not waited for. The
        daemon refuses while the last answer is unfinished."""
        made = self._client.request("POST", self._path + "/messages", {"message": message})
        return Execution(self._client, made["turn"]["id"])

    def ask(self, message, timeout=600.0, on_approval=ask_in_terminal):
        """Sends a message and waits for the answer, a Result."""
        return self.send(message).wait(timeout=timeout, on_approval=on_approval)

    def update(self, *, title=None, model=None, notes=None, archived=None):
        """Changes the chat's title, model, notes, or whether it is archived.
        An empty model or notes goes back to the agent's own."""
        body = {k: v for k, v in {"title": title, "model": model, "notes": notes, "archived": archived}.items() if v is not None}
        return self._client.request("PATCH", self._path, body)

    def memories(self):
        """What this chat's turns saved to the agent's memory."""
        return self._client.request("GET", self._path + "/memories")["memories"]

    def delete(self, forget=False):
        """Deletes the chat and its turns; with forget, also what they saved
        to the agent's memory. Refused while a turn is unfinished."""
        return self._client.request("DELETE", self._path + ("?forget=true" if forget else ""))
