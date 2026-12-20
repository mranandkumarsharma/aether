// The counts beside Runs and Workflows in the sidebar: how many are waiting for
// you, for an approval, an answer, or a check. Read at each redraw, sharing
// what the screen reads.

import { api } from "../core/api.js";
import { realRuns } from "../parts/agents.js";

const NEEDS = ["WAITING_FOR_APPROVAL", "RECOVERY_REQUIRED"];

function show(view, n) {
  const count = document.querySelector('#nav a[href="#' + view + '"] .count');
  if (!count) return;
  count.hidden = n === 0;
  count.textContent = String(n);
  count.setAttribute("aria-label", n === 1 ? "1 needs you" : n + " need you");
  count.title = count.getAttribute("aria-label");
}

export async function updateNav() {
  try {
    const [{ executions }, { runs }] = await Promise.all(
      [api("GET", "/v1/executions?summary=true"), api("GET", "/v1/workflow-runs?summary=true")]);
    show("runs", (await realRuns(executions)).filter((x) => NEEDS.includes(x.state)).length);
    show("workflows", runs.filter((r) => NEEDS.includes(r.state)).length);
  } catch {
    // The screen itself reports a daemon that cannot be reached.
  }
}
