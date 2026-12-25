// What waits for you: runs held for an approval or a check, and workflow runs
// held for an approval or an answer. A step of a workflow run is counted once:
// with its workflow run when that waits too, or else on its own.

import { api } from "../core/api.js";
import { realRuns } from "./agents.js";

export const NEEDS = ["WAITING_FOR_APPROVAL", "RECOVERY_REQUIRED"];

export async function waiting() {
  const [{ executions }, { runs }, { questions }] = await Promise.all(
    [api("GET", "/v1/executions?summary=true&waiting=true"), api("GET", "/v1/workflow-runs?summary=true&waiting=true"), api("GET", "/v1/asked")]);
  const held = runs.filter((r) => NEEDS.includes(r.state));
  const listed = new Set(held.map((r) => r.id));
  return {
    // A step of a workflow run that is listed already is shown with it.
    executions: (await realRuns(executions)).filter((x) => NEEDS.includes(x.state) && !(x.source && x.source.kind === "workflow" && listed.has(x.source.id))),
    runs: held,
    // What other accounts' runs ask you.
    asked: questions || [],
  };
}
