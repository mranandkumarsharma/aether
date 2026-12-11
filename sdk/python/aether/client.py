"""A thin HTTP client for the local Aether daemon. See contracts/api.md."""

import ipaddress
import json
import os
import pathlib
import urllib.error
import urllib.request

from .errors import AetherError

DEFAULT_ADDR = "127.0.0.1:7878"


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


class Client:
    """Connects to the daemon using the token in its data directory."""

    def __init__(self, home=None, addr=None, timeout=10.0):
        home = pathlib.Path(home or os.environ.get("AETHER_HOME") or pathlib.Path.home() / ".aether")
        addr = addr or os.environ.get("AETHER_ADDR") or DEFAULT_ADDR
        host = addr.rsplit(":", 1)[0].strip("[]")
        try:
            loopback = ipaddress.ip_address(host).is_loopback
        except ValueError:
            loopback = False
        # The token must never be sent off this machine.
        if not loopback:
            raise AetherError(f"address {addr!r} is not a loopback IP such as 127.0.0.1")
        self._base = f"http://{addr}"
        self._token_file = home / "token"
        self.timeout = timeout
        # No proxies and no redirects: requests go to the daemon or nowhere.
        self._opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirect)

    def _open(self, method, path, body, headers, timeout):
        try:
            token = self._token_file.read_text().strip()
        except OSError as error:
            raise AetherError(f"cannot read the token; has aetherd been started? ({error.strerror})") from None
        request = urllib.request.Request(self._base + path, method=method, headers=headers)
        request.add_header("Authorization", f"Bearer {token}")
        if body is not None:
            request.data = json.dumps(body).encode()
            request.add_header("Content-Type", "application/json")
        try:
            return self._opener.open(request, timeout=timeout)
        except urllib.error.HTTPError as error:
            with error:
                try:
                    detail = json.load(error)["error"]
                    message, code = detail["message"], detail["code"]
                except (ValueError, KeyError, TypeError):
                    message, code = f"daemon returned HTTP {error.code}", None
            raise AetherError(message, status=error.code, code=code) from None
        except (urllib.error.URLError, OSError) as error:
            raise AetherError(f"cannot contact the daemon: {getattr(error, 'reason', error)}") from None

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
        with self._open("GET", f"/v1/executions/{execution_id}/events", None, headers, 60) as response:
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
