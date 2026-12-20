// Deleting old finished runs, from the Runs screen. Only runs that have finished
// are ever deleted, and the person sees how many before it happens.

import { button, el } from "../core/dom.js";
import { icon } from "./icons.js";
import { api, canBuild } from "../core/api.js";
import { act } from "../core/page.js";

let card;

// cleanupCard is built once, so that what is typed in it survives a redraw.
export function cleanupCard() {
  if (card) return card;
  const days = el("input", { type: "number", min: 0, max: 3650, value: "30", "aria-label": "Days" });
  const result = el("p", { class: "muted", role: "status" });
  const remove = button("Delete them…", { class: "danger", disabled: !canBuild() });
  const ask = (dryRun) => api("POST", "/v1/history/delete", { older_than_days: Number(days.value), dry_run: dryRun });

  act(remove, async () => {
    result.textContent = "";
    if (days.value === "" || !Number.isInteger(Number(days.value)) || Number(days.value) < 0) {
      throw new Error("Enter a whole number of days, 0 or more.");
    }
    const n = Number(days.value);
    const would = await ask(true);
    const total = would.executions + would.workflow_runs;
    if (total === 0) {
      result.textContent = "Nothing finished more than " + n + " days ago.";
      return;
    }
    const question = "Delete " + would.executions + " runs and " + would.workflow_runs + " workflow runs that finished more than " +
      n + " days ago? This cannot be undone. Runs that have not finished are kept.";
    if (!window.confirm(question)) return;
    const done = await ask(false);
    result.textContent = "Deleted " + done.executions + " runs and " + done.workflow_runs + " workflow runs.";
  });

  card = el("div", { class: "card cleanup" },
    el("div", { class: "cleanrow" },
      el("span", { class: "chip-ico control" }, icon("trash", 14)),
      el("span", { class: "words" }, el("strong", {}, "Clean up"), " Delete runs and workflow runs that finished more than"),
      days, el("span", { class: "words" }, "days ago."), el("span", { class: "grow" }), remove),
    !canBuild() && el("p", { class: "muted" }, "To delete, open the page with ./scripts/start.sh"),
    result);
  return card;
}
