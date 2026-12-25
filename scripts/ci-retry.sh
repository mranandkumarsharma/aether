#!/bin/sh
# Starts a CI run again when GitHub had no Mac to run it on. GitHub gives up
# after 15 minutes and marks the run failed, though no test ran.
#
# A run whose tests ran is left alone, whatever they said: that is for a person
# to look at. So is one that a newer push has replaced, since starting it again
# would cancel the newer one. At most four tries in all.
#
#   scripts/ci-retry.sh RUN_ID        (DRY_RUN=1 only says what it would do)
set -eu

run=${1:?usage: scripts/ci-retry.sh RUN_ID}
repo=${GITHUB_REPOSITORY:-mranandkumarsharma/aether}
most=4
pause=${PAUSE:-60}

stop() {
    echo "$1"
    exit 0
}

while :; do
    # One line: status, conclusion, try, workflow, branch.
    set -- $(gh api "repos/$repo/actions/runs/$run" \
        --jq '[.status, .conclusion // "none", .run_attempt, .workflow_id, .head_branch] | map(tostring) | join(" ")')
    status=$1 conclusion=$2 try=$3 workflow=$4 branch=$5
    if [ "$status" != completed ]; then
        [ -n "${DRY_RUN:-}" ] && stop "try $try is still going"
        sleep "$pause"
        continue
    fi
    [ "$conclusion" = failure ] || stop "try $try ended: $conclusion"

    # A job that got a machine has steps, even if only the first ones.
    ran=$(gh api "repos/$repo/actions/runs/$run/attempts/$try/jobs" --jq '[.jobs[] | select((.steps | length) > 0)] | length')
    [ "$ran" = 0 ] || stop "the tests ran on try $try, and failed: a person should look"
    [ "$try" -lt "$most" ] || stop "GitHub had no machine on $try tries: giving up"
    newest=$(gh api "repos/$repo/actions/workflows/$workflow/runs?branch=$branch&per_page=1" --jq '.workflow_runs[0].id')
    [ "$newest" = "$run" ] || stop "run $newest is newer: leaving this one"

    echo "GitHub had no machine for try $try: starting it again"
    [ -n "${DRY_RUN:-}" ] && exit 0
    gh api --method POST "repos/$repo/actions/runs/$run/rerun" >/dev/null
    # The new try takes a moment to show.
    sleep "$pause"
done
