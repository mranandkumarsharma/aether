"""Fixtures that run the real daemon with a fake model."""

import importlib.util
import os
import pathlib
import shutil
import socket
import subprocess
import sys
import tempfile
import textwrap
import time
import uuid

import pytest

from aether import AetherError, Client

REPO = pathlib.Path(__file__).resolve().parents[3]


@pytest.fixture(scope="session")
def aetherd(tmp_path_factory):
    if not shutil.which("go"):
        pytest.skip("Go is needed to build the daemon")
    binary = tmp_path_factory.mktemp("bin") / "aetherd"
    subprocess.run(["go", "build", "-o", str(binary), "./cmd/aetherd"], cwd=REPO, check=True, timeout=300)
    return binary


class Daemon:
    def __init__(self, binary, home):
        self.binary, self.home = binary, home
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            self.addr = f"127.0.0.1:{listener.getsockname()[1]}"
        self.client = Client(home=home)
        self.process = None

    def start(self):
        env = dict(os.environ, AETHER_HOME=str(self.home), AETHER_ADDR=self.addr)
        env["GROQ_API_KEY"] = "not-for-tools"
        env["AETHER_TEST_MODELS"] = "1"
        self.process = subprocess.Popen([str(self.binary)], env=env, stderr=subprocess.DEVNULL)
        deadline = time.monotonic() + 20
        while True:
            try:
                self.client.request("GET", "/v1/health")
                return
            except AetherError:
                if time.monotonic() > deadline:
                    raise
                time.sleep(0.05)

    def kill(self):
        self.process.kill()
        self.process.wait()


@pytest.fixture
def daemon(aetherd):
    # A socket path must be short, which pytest's directories are not.
    home = pathlib.Path(tempfile.mkdtemp(prefix="ae-", dir="/tmp"))
    d = Daemon(aetherd, home)
    d.start()
    yield d
    d.kill()
    shutil.rmtree(home, ignore_errors=True)


@pytest.fixture
def module(tmp_path):
    """Writes a tool file and imports it, as a user's script would."""
    folder = tmp_path / "code"
    folder.mkdir()

    def load(source, path=None):
        path = path or folder / f"tools_{uuid.uuid4().hex}.py"
        path.write_text(textwrap.dedent(source))
        spec = importlib.util.spec_from_file_location(path.stem, path)
        loaded = importlib.util.module_from_spec(spec)
        sys.modules[path.stem] = loaded
        sys.dont_write_bytecode = True
        spec.loader.exec_module(loaded)
        return loaded

    return load
