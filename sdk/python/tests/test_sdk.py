import os
import pathlib
import shutil
import socket
import tempfile
import threading
from typing import Optional

import pytest

from aether import AetherError, Agent, Client, tool


def test_schema_comes_from_the_signature():
    @tool(read_only=True, timeout=5)
    def search(query: str, limit: int = 3, score: float = 0.5, exact: Optional[bool] = None):
        """Search things."""

    spec = search.__aether_tool__
    assert spec["description"] == "Search things."
    assert spec["read_only"] is True and spec["timeout_seconds"] == 5
    assert spec["parameters"] == [
        {"name": "query", "type": "string", "required": True},
        {"name": "limit", "type": "integer", "required": False},
        {"name": "score", "type": "number", "required": False},
        {"name": "exact", "type": "boolean", "required": False},
    ]


def test_tools_need_approval_unless_marked_read_only():
    @tool
    def send(text: str):
        """Send."""

    assert send.__aether_tool__["read_only"] is False


@pytest.mark.parametrize(
    "source",
    [
        "def f(x: str): pass",
        "def f(x):\n '''d'''",
        "def f(x: list):\n '''d'''",
        "def f(*x: str):\n '''d'''",
        "async def f(x: str):\n '''d'''",
        "def f(x: str | None):\n '''d'''",
    ],
)
def test_unsupported_functions_are_rejected(source):
    namespace = {}
    exec(source, namespace)
    with pytest.raises(TypeError):
        tool(namespace["f"])


def test_agent_rejects_unknown_tools():
    with pytest.raises(ValueError):
        Agent("a", "fake:echo", tools=["shell"])
    with pytest.raises(TypeError):
        Agent("a", "fake:echo", tools=[print])


@pytest.fixture
def home():
    path = pathlib.Path(tempfile.mkdtemp(prefix="ae-", dir="/tmp"))
    (path / "token").write_text("t")
    yield path
    shutil.rmtree(path, ignore_errors=True)


def test_missing_daemon_is_explained(home):
    with pytest.raises(AetherError, match="aetherd"):
        Client(home=home).request("GET", "/v1/agents")


def test_token_is_not_sent_from_a_shared_directory(home):
    os.chmod(home, 0o777)
    with pytest.raises(AetherError, match="writable by others"):
        Client(home=home).request("GET", "/v1/agents")


def test_redirects_are_not_followed(home):
    server = socket.socket(socket.AF_UNIX)
    server.bind(str(home / "aether.sock"))
    server.listen()
    seen = []

    def answer():
        connection, _ = server.accept()
        with connection:
            seen.append(connection.recv(4096).split(b"\r\n")[0])
            connection.sendall(b"HTTP/1.1 307 Temporary Redirect\r\nLocation: /elsewhere\r\nContent-Length: 0\r\n\r\n")

    thread = threading.Thread(target=answer, daemon=True)
    thread.start()
    with pytest.raises(AetherError, match="307"):
        Client(home=home).request("GET", "/v1/agents")
    thread.join(5)
    server.close()
    assert seen == [b"GET /v1/agents HTTP/1.1"]
