#!/bin/sh
# Builds Aether, starts the daemon, creates demo agents, and opens the
# dashboard. Press Ctrl-C to stop. Options are passed to examples/demo/setup.py.
set -eu
cd "$(dirname "$0")/.."

python=""
for candidate in python3.13 python3.12 python3.11; do
    if command -v "$candidate" >/dev/null 2>&1; then python=$candidate; break; fi
done
[ -n "$python" ] || { echo "Python 3.11 or later is needed."; exit 1; }

echo "Building..."
go build -o bin/ ./cmd/...

echo "Starting aetherd..."
./bin/aetherd &
daemon=$!
trap 'kill "$daemon" 2>/dev/null || true' EXIT INT TERM

tries=0
until ./bin/aether agent list >/dev/null 2>&1; do
    tries=$((tries + 1))
    if ! kill -0 "$daemon" 2>/dev/null; then
        echo "aetherd did not start. If another one is running, stop it with Ctrl-C and try again."
        exit 1
    fi
    [ "$tries" -lt 60 ] || { echo "aetherd did not become ready."; exit 1; }
    sleep 0.5
done

echo "Creating demo agents..."
PYTHONPATH=sdk/python PYTHONDONTWRITEBYTECODE=1 "$python" examples/demo/setup.py "$@"

# -admin lets the page create agents, workflows, and MCP servers.
if [ -n "${AETHER_NO_BROWSER:-}" ]; then
    ./bin/aether ui -admin -print
else
    ./bin/aether ui -admin
fi
echo
echo "The dashboard is open. Leave this window running; press Ctrl-C to stop Aether."
wait "$daemon"
