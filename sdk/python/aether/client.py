"""A thin HTTP client for the local Aether daemon. See contracts/api.md.

It connects to a socket in the daemon's data directory, which only you can
open, so no other program can pose as the daemon and receive the token.
"""

import http.client
import json
import os
import pathlib
import socket
import urllib.parse

from .errors import AetherError


class _SocketConnection(http.client.HTTPConnection):
    def __init__(self, path, timeout):
        super().__init__("aether", timeout=timeout)
        self._path = path

    def connect(self):
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        sock.settimeout(self.timeout)
        sock.connect(self._path)
        self.sock = sock


class _Response:
    """A response that closes its connection."""

    def __init__(self, connection, response):
        self._connection, self._response = connection, response

    def __enter__(self):
        return self._response

    def __exit__(self, *exc):
        self._response.close()
        self._connection.close()


class Client:
    """Connects to the daemon through its data directory."""

    def __init__(self, home=None, timeout=10.0):
        self._home = pathlib.Path(home or os.environ.get("AETHER_HOME") or pathlib.Path.home() / ".aether")
        self.timeout = timeout

    def _token(self):
        try:
            info = self._home.stat()
            if info.st_uid != os.getuid() or info.st_mode & 0o022:
                raise AetherError(f"{self._home} must belong to you and not be writable by others")
            return (self._home / "token").read_text().strip()
        except OSError as error:
            raise AetherError(f"cannot read the token; has aetherd been started? ({error.strerror})") from None

    def _open(self, method, path, body, headers, timeout):
        headers = dict(headers, Authorization=f"Bearer {self._token()}")
        data = None
        if body is not None:
            data = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        connection = _SocketConnection(str(self._home / "aether.sock"), timeout)
        try:
            connection.request(method, path, body=data, headers=headers)
            response = connection.getresponse()
        except (OSError, http.client.HTTPException) as error:
            connection.close()
            raise AetherError(f"cannot contact the daemon; has aetherd been started? ({error})") from None
        # Redirects are errors: this client never follows them.
        if response.status >= 300:
            try:
                detail = json.load(response)["error"]
                message, code = detail["message"], detail["code"]
            except (ValueError, KeyError, TypeError, OSError):
                message, code = f"daemon returned HTTP {response.status}", None
            connection.close()
            raise AetherError(message, status=response.status, code=code)
        return _Response(connection, response)

    def request(self, method, path, body=None):
        with self._open(method, path, body, {}, self.timeout) as response:
            try:
                return json.load(response)
            except (ValueError, OSError) as error:
                raise AetherError(f"unreadable response from the daemon: {error}") from None

    def events(self, execution_id, after=0):
        """Yields events until the execution completes or stops advancing."""
        headers = {"Accept": "text/event-stream", "Last-Event-ID": str(after)}
        # The daemon sends a comment at least every 15 seconds.
        with self._open("GET", f"/v1/executions/{urllib.parse.quote(execution_id, safe='')}/events", None, headers, 60) as response:
            name = ""
            try:
                for raw in response:
                    key, _, value = raw.decode().rstrip("\n").partition(": ")
                    if key == "event":
                        name = value
                    elif key == "data":
                        if name == "end":
                            return
                        yield json.loads(value)
            except (OSError, ValueError) as error:
                raise AetherError(f"the event stream was interrupted: {error}") from None
        raise AetherError("the event stream closed before the execution ended")
