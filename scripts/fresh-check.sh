#!/bin/sh
# Checks a first run as on a fresh Mac: the given programs (a release's bin
# folder, or a build of this tree) start with an empty home and data folder,
# no keys, and no settings, and the first steps work. Uses the stand-in test
# model, so it needs no key and makes no model calls.
#
#   scripts/fresh-check.sh [BIN_FOLDER]
set -eu
cd "$(dirname "$0")/.."

scratch=$(mktemp -d /tmp/ae-fresh.XXXXXX)
bin=${1:-}
if [ -z "$bin" ]; then
    bin="$scratch/bin"
    go build -o "$bin/" ./cmd/...
fi
daemon=""
cleanup() {
    [ -n "$daemon" ] && kill "$daemon" 2>/dev/null || true
    rm -rf "$scratch"
}
trap cleanup EXIT INT TERM

# Nothing of this Mac's user: a new home, data folder and port, and no keys.
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
export HOME="$scratch/home" AETHER_HOME="$scratch/data" AETHER_ADDR="127.0.0.1:$port" AETHER_TEST_MODELS=1
unset GROQ_API_KEY GEMINI_API_KEY AETHER_TELEGRAM_TOKEN 2>/dev/null || true
mkdir -p "$HOME"

step() { printf '%s… ' "$1"; }
ok() { echo ok; }
fail() { echo "FAILED: $1" >&2; exit 1; }

step "the programs say their version"
"$bin/aether" version | grep -q '^aether ' || fail "aether version"
"$bin/aetherd" -version | grep -q '^aetherd ' || fail "aetherd -version"
ok

step "before the first start, the doctor says how to begin"
out=$("$bin/aether" doctor 2>&1 || true)
echo "$out" | grep -q "FIX  Data folder" || fail "$out"
ok

step "the daemon starts with no keys and an empty data folder"
"$bin/aetherd" >"$scratch/daemon.log" 2>&1 &
daemon=$!
tries=0
until curl -fsS "http://$AETHER_ADDR/v1/health" >/dev/null 2>&1; do
    tries=$((tries + 1))
    [ $tries -gt 100 ] && fail "it did not answer: $(cat "$scratch/daemon.log")"
    sleep 0.1
done
[ "$(stat -f %Lp "$AETHER_HOME")" = 700 ] || fail "the data folder is not private"
ok

step "the doctor finds it running, of this build, with no model key"
out=$("$bin/aether" doctor 2>&1 || true)
echo "$out" | grep -q "ok   Aether is running" || fail "$out"
echo "$out" | grep -q "The Aether running is" && fail "$out"
ok

step "an agent is made and runs"
"$bin/aether" agent create -name first -model fake:echo >/dev/null
"$bin/aether" run first "hello there" 2>/dev/null | grep -q "echo: hello there" || fail "the run"
ok

step "the web page gives a sign-in address"
out=$("$bin/aether" ui -admin -print 2>&1)
echo "$out" | grep -q "http://127.0.0.1:$port/" || fail "no address: $out"
ok

step "the background service file names this aetherd"
"$bin/aether" service install -print | grep -q "<string>$(cd "$bin" && pwd)/aetherd</string>" || fail "service file"
ok

step "Telegram is off without a token, and says how to set it up"
"$bin/aether" telegram status | grep -q "Not set up: no bot token" || fail "telegram"
ok

step "nothing was written outside the new home and data folder"
[ -z "$(find "$scratch/home" -newer "$scratch/daemon.log" -type f ! -path '*/Library/*' 2>/dev/null)" ] || fail "files in home: $(find "$scratch/home" -type f)"
ok

echo "A first run works."
