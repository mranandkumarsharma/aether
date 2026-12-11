#!/bin/sh
# Builds Aether, starts it, and opens the web page. Press Ctrl-C to stop.
set -eu
cd "$(dirname "$0")/.."

go build -o bin/ ./cmd/...
./scripts/default-folders.sh

open_page() {
    # -admin lets the page create agents, workflows, and MCP servers.
    if [ -n "${AETHER_NO_BROWSER:-}" ]; then
        ./bin/aether ui -admin -print
    else
        ./bin/aether ui -admin
    fi
}

if ./bin/aether agent list >/dev/null 2>&1; then
    echo "Aether is already running. To use a newer build, stop it with Ctrl-C first."
    open_page
    exit 0
fi

./bin/aetherd &
daemon=$!
trap 'kill "$daemon" 2>/dev/null || true' EXIT INT TERM

tries=0
until ./bin/aether agent list >/dev/null 2>&1; do
    tries=$((tries + 1))
    kill -0 "$daemon" 2>/dev/null || { echo "Aether did not start; see the message above."; exit 1; }
    [ "$tries" -lt 60 ] || { echo "Aether did not become ready."; exit 1; }
    sleep 0.5
done

open_page
echo "Aether is running. Leave this window open; press Ctrl-C to stop."
wait "$daemon"
