import http.server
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


@pytest.mark.parametrize("addr", ["example.com:80", "10.0.0.1:80", "localhost:80"])
def test_token_is_only_sent_to_loopback(addr, tmp_path):
    with pytest.raises(AetherError, match="loopback"):
        Client(home=tmp_path, addr=addr)


def test_missing_daemon_is_explained(tmp_path):
    with pytest.raises(AetherError, match="aetherd"):
        Client(home=tmp_path, addr="127.0.0.1:1").request("GET", "/v1/agents")


def test_redirects_are_not_followed(tmp_path):
    seen = []

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            seen.append(self.path)
            self.send_response(307)
            self.send_header("Location", "/elsewhere")
            self.end_headers()

        def log_message(self, *args):
            pass

    server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    (tmp_path / "token").write_text("t")
    try:
        with pytest.raises(AetherError, match="307"):
            Client(home=tmp_path, addr=f"127.0.0.1:{server.server_port}").request("GET", "/v1/agents")
    finally:
        server.shutdown()
        server.server_close()
    assert seen == ["/v1/agents"]
