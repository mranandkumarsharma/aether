#!/bin/sh
# Runs examples/eval/tasks.json against one model, on a copy of the made-up
# company in examples/eval/office, with an Aether of its own: your agents, runs
# and files are not touched. Nothing an agent asks to change is approved.
#
#   ./scripts/eval-tasks.sh local:qwen3.5:9b 3
set -eu
cd "$(dirname "$0")/.."
model=${1:?usage: scripts/eval-tasks.sh PROVIDER:MODEL [REPEAT]}
repeat=${2:-1}

work=$(mktemp -d "${TMPDIR:-/tmp}/aether-eval.XXXXXX")
cp -R examples/eval/office "$work/office"
go build -o "$work/" ./cmd/aether ./cmd/aetherd

export AETHER_HOME="$work/home" AETHER_ADDR="${AETHER_EVAL_ADDR:-127.0.0.1:7993}"
"$work/aetherd" >"$work/daemon.log" 2>&1 &
daemon=$!
trap 'kill "$daemon" 2>/dev/null || true' EXIT INT TERM
tries=0
until "$work/aether" agent list >/dev/null 2>&1; do
    tries=$((tries + 1))
    kill -0 "$daemon" 2>/dev/null || { cat "$work/daemon.log"; exit 1; }
    [ "$tries" -lt 60 ] || { echo "Aether did not become ready; see $work/daemon.log"; exit 1; }
    sleep 0.5
done

"$work/aether" agent create -name office -model "$model" \
    -instructions "You help a small company, Fernhill Packaging, with its files. They are in the folder office." \
    -tools list_files,find_files,read_file,search_files,run_python,current_time,write_file,edit_file,move_file,trash_file,make_folder \
    -allow "$work/office" -allow-write "$work/office" >/dev/null

result=0
"$work/aether" eval -agent office -repeat "$repeat" -json "$work/report.json" examples/eval/tasks.json || result=$?
if diff -r examples/eval/office "$work/office" >/dev/null; then
    echo "The company's files are as they were."
else
    echo "The company's files were CHANGED: compare $work/office"
    result=1
fi
echo "Report and runs: $work"
exit "$result"
