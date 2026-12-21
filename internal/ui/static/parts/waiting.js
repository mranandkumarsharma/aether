// What waits for you: runs held for an approval or a check, and workflow runs
// held for an approval or an answer. A step of a workflow run is counted once,
// as its workflow run.

import { api } from "../core/api.js";
import { realRuns } from "./agents.js";

export const NEEDS = ["WAITING_FOR_APPROVAL", "RECOVERY_REQUIRED"];

export async function waiting() {
  const [{ executions }, { runs }] = await Promise.all(
    [api("GET", "/v1/executions?summary=true"), api("GET", "/v1/workflow-runs?summary=true")]);
  return {
    executions: (await realRuns(executions)).filter((x) => NEEDS.includes(x.state) && !(x.source && x.source.kind === "workflow")),
    runs: runs.filter((r) => NEEDS.includes(r.state)),
  };
}
