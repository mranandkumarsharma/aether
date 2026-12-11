// The Workflows screen.

import { area, button, el, empty, field, filled, heading, textBox } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { api, enc, isAdmin } from "../core/api.js";
import { act, decision, detail, draw, list, refresh } from "../core/page.js";
import { ago, dot, finished, modelName, pill } from "../parts/words.js";
import { agents } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";

// draft is the workflow being edited. It lives here, not in the page, so that
// redrawing never loses what you typed.
let draft = null;

function newDraft(key, definition) {
  const steps = (definition ? definition.steps : [{ id: "task1", type: "agent", input: "{{input}}" }])
    .map((step) => ({ agent: "", input: "", message: "", ...step }));
  return { key, id: definition ? definition.id : "", name: definition ? definition.name : "", steps, version: 0 };
}

function changed() {
  draft.version++;
  refresh();
}

// A new step is named for what it does, so names still read well after moving.
function freeStepId(type) {
  const word = type === "agent" ? "task" : "approval";
  for (let n = 1; ; n++) {
    if (!draft.steps.some((s) => s.id === word + n)) return word + n;
  }
}

// bound is a text box that writes straight into an object.
function bound(node, target, key) {
  node.value = target[key];
  node.addEventListener("input", () => { target[key] = node.value; });
  return node;
}

// inserts offers the values a step may use: the input, and earlier answers.
function inserts(box, target, key, index) {
  const values = [["workflow input", "{{input}}"], ...draft.steps.slice(0, index)
    .filter((s) => s.type === "agent")
    .map((s) => ["answer of " + s.id, "{{steps." + s.id + ".output}}"])];
  return el("div", { class: "inserts" }, el("span", { class: "muted" }, "Insert  "), values.map(([label, value]) =>
    button(label, {
      onclick: () => {
        box.setRangeText(value, box.selectionStart, box.selectionEnd, "end");
        target[key] = box.value;
        box.focus();
      },
    })));
}

function move(index, by) {
  const [step] = draft.steps.splice(index, 1);
  draft.steps.splice(index + by, 0, step);
  changed();
}

function stepCard(step, index, agentList) {
  const name = filled(el("input", { type: "text", class: "stepname", "aria-label": "Step name" }), step.id);
  name.addEventListener("change", () => {
    const from = "{{steps." + step.id + ".output}}";
    const next = name.value.trim();
    // Later steps that used this one keep pointing at it.
    for (const s of draft.steps) {
      for (const key of ["input", "message"]) s[key] = s[key].split(from).join("{{steps." + next + ".output}}");
    }
    step.id = next;
    changed();
  });

  const key = step.type === "agent" ? "input" : "message";
  const box = bound(area(3, step.type === "agent" ? "What should this agent do?" : "What should you be asked before continuing?"), step, key);
  let picker = null;
  if (step.type === "agent") {
    const select = el("select", { "aria-label": "Agent" },
      el("option", { value: "" }, "Choose an agent…"),
      agentList.map((a) => el("option", { value: a.name }, a.name + "  —  " + modelName(a.model))));
    select.value = step.agent;
    select.addEventListener("change", () => { step.agent = select.value; });
    picker = field("Agent", select);
  }

  return el("div", { class: "step " + step.type },
    el("div", { class: "stephead" },
      el("span", { class: "number" }, String(index + 1)), name,
      el("span", { class: "pill" + (step.type === "approval" ? " wait" : "") }, step.type === "agent" ? "Agent" : "Your approval"),
      el("span", { class: "grow" }),
      button("↑", { class: "quiet", title: "Move up", disabled: index === 0, onclick: () => move(index, -1) }),
      button("↓", { class: "quiet", title: "Move down", disabled: index === draft.steps.length - 1, onclick: () => move(index, 1) }),
      button("✕", { class: "quiet danger", title: "Remove step", disabled: draft.steps.length === 1,
        onclick: () => { draft.steps.splice(index, 1); changed(); } })),
    picker,
    field(step.type === "agent" ? "Instruction" : "Question for you", box),
    inserts(box, step, key, index));
}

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

function editor(agentList) {
  const name = bound(textBox("my-workflow"), draft, "name");
  const add = (type, label) => button(label, { onclick: () => {
    draft.steps.push({ id: freeStepId(type), type, agent: "", input: "", message: "" });
    changed();
  } });

  const notice = el("span", { class: "notice" }, draft.saved);
  const save = button("Save workflow", { class: "primary", disabled: !isAdmin() });
  act(save, async () => {
    const steps = draft.steps.map((s) => s.type === "agent"
      ? { id: s.id, type: s.type, agent: s.agent, input: s.input }
      : { id: s.id, type: s.type, message: s.message });
    const saved = await api("PUT", "/v1/workflows", { name: draft.name.trim(), steps });
    // Kept on the draft, since saving redraws the page.
    draft = newDraft(saved.id, saved);
    draft.saved = "Saved, version " + saved.version;
    if (location.hash === "#workflows/" + saved.id) draft.version++;
    location.hash = "workflows/" + saved.id;
  });

  const remove = draft.id && isAdmin() && act(button("Delete", { class: "danger" }), async () => {
    if (!window.confirm("Delete the workflow " + draft.name + "? Past runs are kept.")) return;
    await api("DELETE", "/v1/workflows/" + enc(draft.id));
    draft = null;
    location.hash = "workflows";
  });

  return el("div", { class: "page" },
    heading(draft.id ? draft.name : "New workflow", remove),
    draft.id && startBox(draft.id),
    !agentList.length && el("div", { class: "card attention" }, "Create an agent first, on the Agents page."),
    field("Name", name),
    el("h3", {}, "Steps"),
    el("div", { class: "flow" }, draft.steps.map((step, i) => stepCard(step, i, agentList))),
    el("div", { class: "addsteps" }, add("agent", "+ Agent step"), add("approval", "+ Approval step")),
    el("div", { class: "actions" }, save, notice,
      !isAdmin() && el("span", { class: "muted" }, "To save, open the page with ./scripts/start.sh")));
}

// Finished workflow runs, which cannot change, by ID.
const done = new Map();

async function showWorkflowRun(id) {
  const path = "/v1/workflow-runs/" + enc(id);
  const run = done.get(id) || (await api("GET", path));
  if (finished(run.state)) done.set(id, run);
  // Changes an agent step is waiting on are answered here, in place.
  const pending = {};
  for (const step of run.steps) {
    if (step.execution_state === "WAITING_FOR_APPROVAL") {
      const { approvals } = await api("GET", "/v1/executions/" + enc(step.execution_id) + "/approvals");
      pending[step.id] = approvals.filter((a) => a.state === "PENDING");
    }
  }
  draw(detail, [run, pending], () => el("div", { class: "page" },
    el("div", { class: "pagehead" }, el("h1", {}, run.name), pill(run.state), el("span", { class: "grow" }),
      el("a", { class: "button", href: "#workflows/" + run.workflow_id }, "Edit or run again"),
      !finished(run.state) && act(button("Cancel", { class: "danger" }), () => api("POST", path + "/cancel"))),
    el("div", { class: "you" }, run.input),
    run.error && el("div", { class: "card" }, el("pre", {}, run.error)),
    el("div", { class: "flow" }, run.steps.map((step, i) => {
      const answer = (value) => () => api("POST", path + "/decision", { step: step.id, decision: value });
      const waiting = step.state === "WAITING_FOR_APPROVAL";
      return el("div", { class: "step " + step.type },
        el("div", { class: "stephead" }, el("span", { class: "number" }, String(i + 1)), el("strong", {}, step.id),
          pill(step.execution_state || step.state), el("span", { class: "grow" }),
          step.execution_id && el("a", { href: "#runs/" + step.execution_id }, "Details")),
        waiting && el("pre", {}, step.prompt),
        waiting && el("div", { class: "actions" },
          decision(button("Approve", { class: "primary" }), answer("approve")),
          decision(button("Deny"), answer("deny"))),
        (pending[step.id] || []).map(approvalCard),
        step.execution_state === "RECOVERY_REQUIRED" && el("p", {}, "Open Details to say what happened."),
        step.type === "agent" && step.output && markdown(step.output));
    }))));
}

export async function showWorkflows(id) {
  const [{ workflows }, { runs }, agentList] = await Promise.all(
    [api("GET", "/v1/workflows"), api("GET", "/v1/workflow-runs?summary=true"), agents()]);
  draw(list, [workflows.map((w) => w.id), runs.map((r) => [r.id, r.state, ago(r.created_at)])], () => [
    el("a", { class: "button primary wideb", href: "#workflows/new" }, "+ New workflow"),
    workflows.length ? el("div", { class: "listhead" }, "Saved") : null,
    ...workflows.map((w) =>
      el("a", { class: "item" + (w.id === id ? " on" : ""), href: "#workflows/" + w.id },
        el("div", { class: "title" }, w.name), el("div", { class: "meta" }, w.steps.map((s) => s.id).join(" → ")))),
    runs.length ? el("div", { class: "listhead" }, "Runs") : null,
    ...runs.map((r) =>
      el("a", { class: "item" + (r.id === id ? " on" : ""), href: "#workflows/" + r.id },
        el("div", { class: "title" }, r.input),
        el("div", { class: "meta" }, dot(r.state), r.name + " · " + ago(r.created_at)))),
  ]);

  if (id.startsWith("run_")) return showWorkflowRun(id);
  const definition = workflows.find((w) => w.id === id);
  if (id !== "new" && !definition) {
    return draw(detail, "none", () => el("div", { class: "page" }, empty("Workflows",
      "Chain agents into steps, and stop for your approval wherever you like.",
      el("a", { class: "button primary", href: "#workflows/new" }, "Build a workflow"))));
  }
  if (!draft || draft.key !== id) draft = newDraft(id, definition);
  draw(detail, [draft.version, agentList.map((a) => a.id)], () => editor(agentList));
}
