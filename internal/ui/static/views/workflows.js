// The Workflows screen.

import { button, el, empty, field, heading, textBox, area } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { api, enc, isAdmin } from "../core/api.js";
import { act, decision, detail, draw, folding, forget, list, refresh, route } from "../core/page.js";
import { ago, dot, finished, pill } from "../parts/words.js";
import { agents } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";
import { addStep, editorContext, stepList, timerActivity, triggerEditor } from "../parts/step-editor.js";
import { versionsPanel } from "../parts/versions.js";
import { readFile, saveFile } from "../parts/portable.js";
import { applyFilter, filterBar, hadFocus, nothingMatches } from "../parts/filter.js";
import { fromDefinition, names_, newStep, toDefinition } from "../parts/workflow-model.js";

// draft is the workflow being edited. It lives here, not in the page, so that
// redrawing never loses what you typed.
let draft = null;

function newDraft(key, definition) {
  const steps = definition ? definition.steps.map(fromDefinition) : [newStep("agent", "task1")];
  if (!definition) steps[0].input = "{{input}}";
  const triggers = (definition ? definition.triggers : []).map((t) => ({
    input: "", enabled: false, every: "", cron: "", zone: "", ...t, kind: t.cron ? "cron" : "every",
  }));
  const params = definition ? definition.params.join(", ") : "";
  const limits = definition ? definition.limits : {};
  return {
    key, id: definition ? definition.id : "", name: definition ? definition.name : "", params, steps, triggers, version: 0,
    minutes: String(limits.max_minutes || ""), tokens: String(limits.max_tokens || ""),
  };
}

function changed() {
  draft.version++;
  refresh();
}

// bound is a text box that writes straight into an object.
function bound(node, target, key) {
  node.value = target[key];
  node.addEventListener("input", () => { target[key] = node.value; });
  return node;
}

// The kinds of step the daemon offers, read once.
let kinds = null;

// Finished workflow runs, which cannot change, by ID.
const done = new Map();

function startBox(workflowId) {
  const input = area(2, "Input for this run — what “workflow input” stands for");
  const start = button("Run workflow", { class: "primary" });
  act(start, async () => {
    if (!input.value.trim()) throw new Error("Enter an input first.");
    const run = await api("POST", "/v1/workflows/" + enc(workflowId) + "/runs", { input: input.value });
    location.hash = "workflows/" + run.id;
  });
  return el("div", { class: "card" }, field("Run it", input), el("div", { class: "actions" }, start));
}

// restore puts an earlier version into the editor. It is not saved until you
// save it, and then it becomes the newest version.
function restore(version) {
  const loaded = newDraft(draft.key, version);
  Object.assign(loaded, { id: draft.id, name: draft.name, version: draft.version + 1 });
  loaded.saved = "Loaded version " + version.version + ". Save to make it the newest version.";
  draft = loaded;
  refresh();
}

// open shows a draft that is not saved, as a new workflow.
function openAsNew(definition, saved) {
  draft = newDraft("new", definition);
  draft.saved = saved;
  forget(detail);
  if (location.hash === "#workflows/new") refresh();
  else location.hash = "workflows/new";
}

function editor(agentList, nodeKinds, workflowList, activity, versions, definition) {
  const name = bound(textBox("my-workflow"), draft, "name");
  const context = editorContext(draft, agentList, nodeKinds, changed, workflowList);

  const notice = el("span", { class: "notice" }, draft.saved);
  const save = button("Save workflow", { class: "primary", disabled: !isAdmin() });
  act(save, async () => {
    const triggers = draft.triggers.map((t) => {
      const out = { id: t.id, type: t.type };
      if (t.kind === "cron") {
        out.cron = t.cron.trim();
        if (t.zone.trim()) out.zone = t.zone.trim();
      } else {
        out.every = t.every.trim();
      }
      if (t.input) out.input = t.input;
      if (t.enabled) out.enabled = true;
      return out;
    });
    const saved = await api("PUT", "/v1/workflows", { name: draft.name.trim(), params: names_(draft.params),
      limits: { max_minutes: Number(draft.minutes) || 0, max_tokens: Number(draft.tokens) || 0 },
      steps: draft.steps.map(toDefinition), triggers });
    // Kept on the draft, since saving redraws the page.
    draft = newDraft(saved.id, saved);
    draft.saved = "Saved, version " + saved.version;
    if (location.hash === "#workflows/" + saved.id) draft.version++;
    location.hash = "workflows/" + saved.id;
  });

  const importer = el("input", { type: "file", accept: "application/json,.json", "aria-label": "Import a workflow file" });
  importer.addEventListener("change", async () => {
    try {
      const file = importer.files[0];
      openAsNew(await readFile(file), "Imported " + file.name + ". Review it, then save. Its timers are switched off.");
    } catch (error) {
      notice.textContent = error.message;
      importer.value = "";
    }
  });
  const duplicate = draft.id && button("Duplicate", { class: "quiet", onclick: () => {
    const copy = { ...definition, id: "", name: definition.name + "-copy", triggers: definition.triggers.map((t) => ({ ...t, enabled: false })) };
    openAsNew(copy, "A copy of " + definition.name + ". Rename it if you like, then save. Its timers are switched off.");
  } });
  const exportFile = draft.id && button("Export", { class: "quiet", onclick: () => saveFile(definition) });

  const remove = draft.id && isAdmin() && act(button("Delete", { class: "danger" }), async () => {
    if (!window.confirm("Delete the workflow " + draft.name + "? Past runs are kept.")) return;
    const removed = draft.id;
    await api("DELETE", "/v1/workflows/" + enc(removed));
    draft = null;
    // Only if still looking at it: by now the person may have moved on.
    if (route().id === removed) location.hash = "workflows";
  });

  return el("div", { class: "page" },
    heading(draft.id ? draft.name : "New workflow", duplicate, exportFile, remove),
    !draft.id && field("Or import a workflow file", importer),
    draft.id && startBox(draft.id),
    !agentList.length && el("div", { class: "card attention" }, "Create an agent first, on the Agents page."),
    field("Name", name),
    field("Params: variables another workflow may give it, separated by commas (each is empty if not given)",
      bound(textBox("who, topic"), draft, "params")),
    el("div", { class: "two" },
      field("Stop a run after this many minutes (empty for no limit; counts waiting too)",
        bound(el("input", { type: "number", min: 1, max: 10080, placeholder: "no limit", "aria-label": "Minutes limit" }), draft, "minutes")),
      field("Stop a run after this many tokens (empty for no limit)",
        bound(el("input", { type: "number", min: 1000, max: 10000000, placeholder: "no limit", "aria-label": "Tokens limit" }), draft, "tokens"))),
    triggerEditor(context),
    activity.length > 0 && timerActivity(activity),
    versions.length > 1 && versionsPanel(versions, restore),
    el("h3", {}, "Steps"),
    stepList(context, draft.steps, 1),
    addStep(context, draft.steps),
    el("div", { class: "actions" }, save, notice,
      !isAdmin() && el("span", { class: "muted" }, "To save, open the page with ./scripts/start.sh")));
}

async function showWorkflowRun(id) {
  const path = "/v1/workflow-runs/" + enc(id);
  const run = done.get(id) || (await api("GET", path));
  if (finished(run.state)) done.set(id, run);
  // Changes an agent step is waiting on are answered here, in place.
  const pending = {};
  for (const step of run.steps) {
    if (step.execution_state === "WAITING_FOR_APPROVAL") {
      const { approvals } = await api("GET", "/v1/executions/" + enc(step.execution_id) + "/approvals");
      pending[step.position] = approvals.filter((a) => a.state === "PENDING");
    }
  }
  const variables = Object.entries(run.variables || {});
  draw(detail, [run, pending], () => el("div", { class: "page" },
    el("div", { class: "pagehead" }, el("h1", {}, run.name), pill(run.state), el("span", { class: "grow" }),
      el("a", { class: "button", href: "#workflows/" + run.workflow_id }, "Edit or run again"),
      !finished(run.state) && act(button("Cancel", { class: "danger" }), () => api("POST", path + "/cancel"))),
    run.trigger && el("p", { class: "muted" }, "Started by the timer " + run.trigger),
    run.parent_run_id && el("p", { class: "muted" }, "Started by a step of ", el("a", { href: "#workflows/" + run.parent_run_id }, "another run")),
    el("div", { class: "you" }, run.input),
    run.error && el("div", { class: "card" }, el("pre", {}, run.error)),
    el("div", { class: "flow" }, run.steps.map((step, i) => {
      const answer = (value) => () => api("POST", path + "/decision", { step: step.id, decision: value });
      const waiting = step.state === "WAITING_FOR_APPROVAL";
      return el("div", { class: "step " + step.type },
        el("div", { class: "stephead" }, el("span", { class: "number" }, String(i + 1)), el("strong", {}, step.id),
          step.block && el("span", { class: "muted" }, step.block),
          pill(step.execution_state || step.child_state || step.state), el("span", { class: "grow" }),
          step.execution_id && el("a", { href: "#runs/" + step.execution_id }, "Details"),
          step.child_run_id && el("a", { href: "#workflows/" + step.child_run_id }, "Open its run")),
        step.state === "SLEEPING" && step.wake_at && el("p", { class: "muted" }, "Sleeping until " + new Date(step.wake_at).toLocaleString()),
        step.error && el("p", { class: "muted" }, step.error),
        step.type === "approval" && step.prompt && el("pre", {}, step.prompt),
        waiting && el("div", { class: "actions" },
          decision(button("Approve", { class: "primary" }), answer("approve")),
          decision(button("Deny"), answer("deny"))),
        (pending[step.position] || []).map(approvalCard),
        step.execution_state === "RECOVERY_REQUIRED" && el("p", {}, "Open Details to say what happened."),
        step.type === "agent" && step.output && markdown(step.output),
        (step.type === "tool" || step.type === "workflow") && step.output && el("pre", {}, step.output));
    })),
    variables.length ? folding(run.id + "-variables", { class: "more" }, "Variables",
      el("table", { class: "events" }, variables.map(([name, value]) => el("tr", {}, el("td", {}, name), el("td", {}, value))))) : null));
}

export async function showWorkflows(id) {
  const [{ workflows }, { runs }, agentList] = await Promise.all(
    [api("GET", "/v1/workflows"), api("GET", "/v1/workflow-runs?summary=true"), agents()]);
  if (!kinds) kinds = (await api("GET", "/v1/workflow-nodes")).nodes;
  // The address may have changed while this was loading, such as when a save
  // moves from "new" to the saved workflow. What was loaded is then stale, and
  // using it would replace the draft that the new address shows.
  if (route().id !== id) return;
  const cursor = hadFocus("flowruns");
  draw(list, [workflows.map((w) => w.id), runs.map((r) => [r.id, r.state, ago(r.created_at)])], () => [
    el("a", { class: "button primary wideb", href: "#workflows/new" }, "+ New workflow"),
    workflows.length ? el("div", { class: "listhead" }, "Saved") : null,
    ...workflows.map((w) =>
      el("a", { class: "item" + (w.id === id ? " on" : ""), href: "#workflows/" + w.id },
        el("div", { class: "title" }, w.name + (w.triggers.some((t) => t.enabled) ? "  ⏰" : "")),
        el("div", { class: "meta" }, w.steps.map((s) => s.id).join(" → ")))),
    runs.length ? el("div", { class: "listhead" }, "Runs") : null,
    runs.length ? filterBar("flowruns") : null,
    ...runs.map((r) =>
      el("a", {
        class: "item" + (r.id === id ? " on" : ""), href: "#workflows/" + r.id,
        "data-state": r.state, "data-text": (r.input + " " + r.name + " " + (r.trigger || "") + " " + r.state).toLowerCase(),
      },
      el("div", { class: "title" }, r.input),
      el("div", { class: "meta" }, dot(r.state), r.name + (r.trigger ? " · ⏰ " + r.trigger : "") + (r.parent_run_id ? " · inside another" : "") + " · " + ago(r.created_at)))),
    nothingMatches(),
  ]);
  applyFilter("flowruns", cursor);

  if (id.startsWith("run_")) return showWorkflowRun(id);
  const definition = workflows.find((w) => w.id === id);
  if (id !== "new" && !definition) {
    return draw(detail, "none", () => el("div", { class: "page" }, empty("Workflows",
      "Chain agents into steps, branch, repeat, wait, and stop for your approval wherever you like.",
      el("a", { class: "button primary", href: "#workflows/new" }, "Build a workflow"))));
  }
  if (!draft || draft.key !== id) draft = newDraft(id, definition);
  // What the saved timers have done, kept current with the rest of the page.
  const activity = definition && definition.triggers.length
    ? (await api("GET", "/v1/workflows/" + enc(definition.id) + "/timers")).timers : [];
  const versions = definition ? (await api("GET", "/v1/workflows/" + enc(definition.id) + "/versions")).workflows : [];
  if (route().id !== id) return;
  draw(detail, [draft.version, agentList.map((a) => a.id), workflows.map((w) => w.name), activity, versions.map((v) => v.id)],
    () => editor(agentList, kinds, workflows, activity, versions, definition));
}
