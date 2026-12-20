// The Workflows screen: the builder (a flow on a canvas, with the settings of
// what is selected beside it), the list of workflows, and their runs.

import { button, el, empty, field, textBox, area } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { api, canBuild, enc } from "../core/api.js";
import { act, decision, detail, draw, folding, forget, list, refresh, route } from "../core/page.js";
import { ago, dot, finished, pill } from "../parts/words.js";
import { agents } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";
import { editorContext, newTrigger, stepFields, triggerActivity, triggerEditor, tryPanel } from "../parts/step-editor.js";
import { versionsPanel } from "../parts/versions.js";
import { readFile, saveFile } from "../parts/portable.js";
import { applyFilter, filterBar, hadFocus, nothingMatches } from "../parts/filter.js";
import { allSteps, copyStep, describeTrigger, freeStepId, fromDefinition, locate, names_, newStep, renameReferences, restoreSnapshot, snapshot, toDefinition } from "../parts/workflow-model.js";
import { flowchart, kindOf, refreshNode, refreshStart } from "../parts/flow-canvas.js";
import { closePicker, openPicker } from "../parts/node-picker.js";
import { icon } from "../parts/icons.js";
import { fact, idWithCopy, pageTitle, share, sideCard, strip, tickElapsed, tookOrGoing } from "../parts/activity.js";

// draft is the workflow being edited. It lives here, not in the page, so that
// redrawing never loses what you typed.
let draft = null;

function newDraft(key, definition) {
  const steps = definition ? definition.steps.map(fromDefinition) : [newStep("agent", "task1")];
  if (!definition) steps[0].input = "{{input}}";
  const triggers = (definition ? definition.triggers : []).map((t) => ({
    ...newTrigger(t.type, t.id), ...t, kind: t.cron ? "cron" : "every",
  }));
  const params = definition ? definition.params.join(", ") : "";
  const limits = definition ? definition.limits : {};
  const made = {
    key, id: definition ? definition.id : "", name: definition ? definition.name : "", params, steps, triggers, version: 0,
    minutes: String(limits.max_minutes || ""), tokens: String(limits.max_tokens || ""),
    // A new workflow opens on its first step; a saved one on its settings and Run.
    selected: definition ? "" : steps[0].uid, history: [], future: [], scroll: { canvas: 0, inspector: 0 }, zoom: 1,
  };
  made.lastSnap = snapshot(made);
  return made;
}

function changed() {
  draft.version++;
  refresh();
}

// ---- Undo: each change made with the mouse is one step back; typing is
// grouped, and becomes a step back when you pause or do something else.

function commit() {
  // A timer may come due after the workflow was closed or deleted.
  if (!draft) return;
  const now = snapshot(draft);
  if (now === draft.lastSnap) return;
  draft.history.push(draft.lastSnap);
  if (draft.history.length > 100) draft.history.shift();
  draft.future = [];
  draft.lastSnap = now;
}

function mutate(work) {
  commit();
  work();
  commit();
  changed();
}

function travel(back) {
  // Typing not yet recorded becomes its own step first (which ends any redo).
  commit();
  const from = back ? draft.history : draft.future;
  const to = back ? draft.future : draft.history;
  if (!from.length) return;
  to.push(draft.lastSnap);
  draft.lastSnap = from.pop();
  restoreSnapshot(draft, draft.lastSnap);
  if (draft.selected && draft.selected !== "trigger" && !locate(draft.steps, draft.selected)) draft.selected = "";
  changed();
}
const undo = () => travel(true);
const redo = () => travel(false);

let typingTimer = 0;
function typed() {
  const at = draft.selected && locate(draft.steps, draft.selected);
  const canvas = document.querySelector(".builder .canvas");
  if (at && canvas) refreshNode(canvas, at.step);
  if (draft.selected === "trigger" && canvas) refreshStart(canvas, draft);
  clearTimeout(typingTimer);
  const typedInto = draft;
  typingTimer = setTimeout(() => {
    // Typing belongs to the workflow it was done in, not one opened since.
    if (draft !== typedInto) return;
    commit();
    const undoButton = document.querySelector(".builder [aria-label='Undo']");
    if (undoButton) undoButton.disabled = !draft.history.length;
  }, 700);
}

// ---- Changing the steps

const PRESET_NAMES = { http_request: "request", web_fetch: "page", notify: "notify" };

function freeName(base) {
  const taken = new Set([...allSteps(draft.steps)].map((s) => s.id));
  let n = 1;
  while (taken.has(base + n)) n++;
  return base + n;
}

function select(key) {
  closePicker();
  if (draft.selected === key) return;
  draft.selected = key;
  draft.scroll.inspector = 0;
  changed();
}

function insert(agentList, steps, index, option) {
  const step = newStep(option.type, option.tool ? freeName(PRESET_NAMES[option.key] || "tool") : freeStepId(draft.steps, option.type));
  if (option.tool) {
    step.tool = option.tool;
    step.preset = option.tool;
    step.arguments = JSON.stringify(option.arguments, null, 2);
    const able = agentList.find((a) => a.tools.includes(option.tool));
    if (able) step.agent = able.name;
  }
  if ((option.type === "agent" || option.type === "tool") && !step.agent && agentList.length === 1) step.agent = agentList[0].name;
  mutate(() => {
    steps.splice(index, 0, step);
    draft.selected = step.uid;
  });
}

function move(uid, steps, index) {
  const from = locate(draft.steps, uid);
  if (!from || (from.list === steps && (index === from.index || index === from.index + 1))) return;
  mutate(() => {
    from.list.splice(from.index, 1);
    steps.splice(from.list === steps && index > from.index ? index - 1 : index, 0, from.step);
  });
}

function shift(uid, by) {
  const at = locate(draft.steps, uid);
  if (!at || at.index + by < 0 || at.index + by >= at.list.length) return;
  mutate(() => {
    at.list.splice(at.index, 1);
    at.list.splice(at.index + by, 0, at.step);
  });
}

function duplicate(uid) {
  const at = locate(draft.steps, uid);
  if (!at) return;
  const copy = copyStep(draft.steps, at.step);
  mutate(() => {
    at.list.splice(at.index + 1, 0, copy);
    draft.selected = copy.uid;
  });
}

function remove(uid) {
  const at = locate(draft.steps, uid);
  if (!at) return;
  if (at.list === draft.steps && draft.steps.length === 1) {
    draft.saved = "A workflow needs at least one step.";
    changed();
    return;
  }
  mutate(() => {
    at.list.splice(at.index, 1);
    draft.selected = "";
  });
}

// ---- Keys: they act only while the builder is on screen.

document.addEventListener("keydown", (e) => {
  if (!draft || !document.querySelector(".builder")) return;
  if (document.querySelector(".picker-pop")) return;
  const mod = e.metaKey || e.ctrlKey;
  const key = e.key.toLowerCase();
  const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
  if (mod && key === "s") {
    e.preventDefault();
    document.querySelector(".builder .save")?.click();
  } else if (mod && !typing && (key === "z" || key === "y")) {
    e.preventDefault();
    if (key === "y" || e.shiftKey) redo();
    else undo();
  } else if (typing) {
    return;
  } else if ((e.key === "Delete" || e.key === "Backspace") && draft.selected && draft.selected !== "trigger") {
    e.preventDefault();
    remove(draft.selected);
  } else if (mod && key === "d" && draft.selected && draft.selected !== "trigger") {
    e.preventDefault();
    duplicate(draft.selected);
  } else if (e.key === "Escape" && draft.selected) {
    select("");
  }
});

// ---- The editor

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
  return el("div", { class: "card runbox" }, field("Run it", input), el("div", { class: "actions" }, start));
}

// restore puts an earlier version into the editor. It is not saved until you
// save it, and then it becomes the newest version.
function restore(version) {
  const loaded = newDraft(draft.key, version);
  Object.assign(loaded, { id: draft.id, name: draft.name, version: draft.version + 1 });
  loaded.history = [...draft.history, draft.lastSnap];
  loaded.lastSnap = snapshot(loaded);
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

function panelHead(chipClass, iconName, title, text) {
  return el("div", { class: "panelhead" }, el("span", { class: "chip-ico " + chipClass }, icon(iconName, 18)),
    el("div", {}, el("h2", {}, title), text && el("p", { class: "muted" }, text)));
}

function stepPanel(context, step) {
  const kind = kindOf(context, step);
  const name = el("input", { type: "text", class: "stepname", "aria-label": "Step name" });
  name.value = step.id;
  name.addEventListener("change", () => {
    const next = name.value.trim();
    if (!next || next === step.id) return;
    mutate(() => {
      renameReferences(draft.steps, step.id, next);
      step.id = next;
    });
  });
  const handler = el("input", { type: "checkbox", checked: step.handler, "aria-label": "Handle a failure" });
  handler.addEventListener("change", () => mutate(() => { step.handler = handler.checked; }));
  const at = locate(draft.steps, step.uid);
  return el("div", { class: "panel step " + kind.category + " " + step.type },
    panelHead(kind.category, kind.icon, kind.name, kind.description),
    field("Step name (later steps use its answer as {{steps." + step.id + ".output}})", name),
    stepFields(context, step),
    (step.type === "agent" || step.type === "tool") && tryPanel(context, step),
    el("label", { class: "inline handler" }, handler, "If this step fails, run other steps instead (the error is {{vars.error}})"),
    el("div", { class: "actions stepactions" },
      button([icon("copy", 14), " Duplicate step"], { onclick: () => duplicate(step.uid), title: "Duplicate (⌘D)" }),
      button([icon("up", 14), " Up"], { onclick: () => shift(step.uid, -1), disabled: at.index === 0, title: "Move up" }),
      button([icon("down", 14), " Down"], { onclick: () => shift(step.uid, 1), disabled: at.index === at.list.length - 1, title: "Move down" }),
      el("span", { class: "grow" }),
      button([icon("trash", 14), " Delete step"], { class: "danger", onclick: () => remove(step.uid), title: "Delete (⌫)" })));
}

function workflowPanel(agentList, versions) {
  const importer = el("input", { type: "file", accept: "application/json,.json", "aria-label": "Import a workflow file" });
  importer.addEventListener("change", async () => {
    try {
      const file = importer.files[0];
      openAsNew(await readFile(file), "Imported " + file.name + ". Review it, then save. Its triggers are switched off.");
    } catch (error) {
      draft.saved = error.message;
      importer.value = "";
      changed();
    }
  });
  return el("div", { class: "panel" },
    panelHead("trigger", "workflow", "Workflow", "Click a step on the canvas to change it, or a + to add one."),
    draft.id && startBox(draft.id),
    !draft.id && field("Or import a workflow file", importer),
    !agentList.length && el("div", { class: "card attention" }, "Create an agent first, on the Agents page."),
    field("Params: variables another workflow may give it, separated by commas (each is empty if not given)",
      bound(textBox("who, topic"), draft, "params")),
    el("div", { class: "two" },
      field("Stop a run after this many minutes (counts waiting too)",
        bound(el("input", { type: "number", min: 1, max: 10080, placeholder: "no limit", "aria-label": "Minutes limit" }), draft, "minutes")),
      field("Stop a run after this many tokens",
        bound(el("input", { type: "number", min: 1000, max: 10000000, placeholder: "no limit", "aria-label": "Tokens limit" }), draft, "tokens"))),
    versions.length > 1 && versionsPanel(versions, restore),
    el("div", { class: "keys muted" },
      el("strong", {}, "Keys"), " ⌘S save · ⌘Z undo · ⇧⌘Z redo · ⌘D duplicate · ⌫ delete the selected step · Esc back here"));
}

function editor(agentList, nodeKinds, workflowList, activity, versions, definition) {
  const context = editorContext(draft, agentList, nodeKinds, changed, workflowList);
  const name = bound(el("input", { type: "text", class: "wfname", placeholder: "my-workflow", "aria-label": "Workflow name" }), draft, "name");

  const notice = el("span", { class: "notice" }, draft.saved);
  const save = button("Save workflow", { class: "primary save", disabled: !canBuild(), title: "Save (⌘S)" });
  act(save, async () => {
    commit();
    const triggers = draft.triggers.map((t) => {
      const out = { id: t.id, type: t.type };
      if (t.type === "folder") {
        out.folder = t.folder.trim();
        if (t.pattern.trim()) out.pattern = t.pattern.trim();
      } else if (t.type === "timer" && t.kind === "cron") {
        out.cron = t.cron.trim();
        if (t.zone.trim()) out.zone = t.zone.trim();
      } else if (t.type === "timer") {
        out.every = t.every.trim();
      }
      if (t.input && t.type !== "folder") out.input = t.input;
      if (t.enabled) out.enabled = true;
      return out;
    });
    const saved = await api("PUT", "/v1/workflows", { name: draft.name.trim(), params: names_(draft.params),
      limits: { max_minutes: Number(draft.minutes) || 0, max_tokens: Number(draft.tokens) || 0 },
      steps: draft.steps.map(toDefinition), triggers });
    // Kept on the draft, since saving redraws the page.
    const history = [...draft.history, draft.lastSnap];
    draft = newDraft(saved.id, saved);
    draft.history = history;
    draft.saved = "Saved, version " + saved.version;
    if (location.hash === "#workflows/" + saved.id) draft.version++;
    location.hash = "workflows/" + saved.id;
  });

  const copy = draft.id && button("Duplicate", { class: "quiet", onclick: () => {
    const c = { ...definition, id: "", name: definition.name + "-copy", triggers: definition.triggers.map((t) => ({ ...t, enabled: false })) };
    openAsNew(c, "A copy of " + definition.name + ". Rename it if you like, then save. Its triggers are switched off.");
  } });
  const exportFile = draft.id && button("Export", { class: "quiet", onclick: () => saveFile(definition) });
  const removeWorkflow = draft.id && canBuild() && act(button("Delete", { class: "quiet danger" }), async () => {
    if (!window.confirm("Delete the workflow " + draft.name + "? Past runs are kept.")) return;
    const removed = draft.id;
    await api("DELETE", "/v1/workflows/" + enc(removed));
    clearTimeout(typingTimer);
    draft = null;
    // Only if still looking at it: by now the person may have moved on.
    if (route().id === removed) location.hash = "workflows";
  });
  const runButton = draft.id && button([icon("start", 13), " Run"], { class: "quiet", onclick: () => {
    select("");
    requestAnimationFrame(() => document.querySelector(".builder .runbox textarea")?.focus());
  } });

  const header = el("div", { class: "bhead" },
    el("a", { class: "button quiet back", href: "#workflows", title: "All workflows" }, icon("back", 15), "Workflows"),
    name, notice, el("span", { class: "grow" }),
    button(icon("undo", 16), { class: "quiet icon", "aria-label": "Undo", title: "Undo (⌘Z)", disabled: !draft.history.length, onclick: undo }),
    button(icon("redo", 16), { class: "quiet icon", "aria-label": "Redo", title: "Redo (⇧⌘Z)", disabled: !draft.future.length, onclick: redo }),
    runButton, copy, exportFile, removeWorkflow, save,
    !canBuild() && el("span", { class: "muted" }, "To save, open the page with ./scripts/start.sh"));

  const canvas = el("div", { class: "canvas" },
    flowchart({
      draft, kinds: nodeKinds, selected: draft.selected, select,
      pick: (steps, index, anchor) => openPicker(anchor, nodeKinds, (option) => insert(agentList, steps, index, option)),
      move,
    }));
  canvas.addEventListener("click", (e) => { if (e.target === canvas || e.target.classList.contains("chart")) select(""); });
  canvas.addEventListener("scroll", () => { draft.scroll.canvas = canvas.scrollTop; });
  const stage = el("div", { class: "stage" }, canvas, zoomBar(canvas));

  const selectedStep = draft.selected && draft.selected !== "trigger" && locate(draft.steps, draft.selected);
  const inspector = el("aside", { class: "inspector", "aria-label": "Settings", "data-selected": draft.selected || "workflow" },
    selectedStep ? stepPanel(context, selectedStep.step)
      : draft.selected === "trigger" ? el("div", { class: "panel" },
        panelHead("trigger", "start", "When it starts", ""),
        triggerEditor(context), activity.length > 0 && triggerActivity(draft.id, activity))
        : workflowPanel(agentList, versions));
  inspector.addEventListener("input", typed);
  inspector.addEventListener("change", typed);
  inspector.addEventListener("scroll", () => { draft.scroll.inspector = inspector.scrollTop; });

  return el("div", { class: "builder" }, header, el("div", { class: "bbody" }, stage, inspector));
}

// ---- Zoom: a large workflow can be seen whole. Kept per open workflow, not
// part of undo, and changed without redrawing the page.

const ZOOMS = [0.4, 0.5, 0.67, 0.8, 0.9, 1, 1.1, 1.25, 1.5];

function setZoom(canvas, value) {
  draft.zoom = Math.min(1.5, Math.max(0.4, Math.round(value * 100) / 100));
  const chart = canvas.querySelector(".chart");
  if (chart) chart.style.zoom = String(draft.zoom);
  const label = canvas.parentElement && canvas.parentElement.querySelector(".zoombar .level");
  if (label) label.textContent = Math.round(draft.zoom * 100) + "%";
}

function zoomBar(canvas) {
  requestAnimationFrame(() => {
    // The first time a workflow is shown, one wider than the canvas is fitted to it.
    if (!draft.fitted) {
      draft.fitted = true;
      const chart = canvas.querySelector(".chart");
      const width = chart ? chart.getBoundingClientRect().width : 0;
      if (width > canvas.clientWidth - 24) draft.zoom = Math.max(0.5, (canvas.clientWidth - 48) / width);
    }
    setZoom(canvas, draft.zoom);
  });
  const step = (up) => () => {
    const next = up ? ZOOMS.find((z) => z > draft.zoom + 0.001) : [...ZOOMS].reverse().find((z) => z < draft.zoom - 0.001);
    if (next) setZoom(canvas, next);
  };
  const fit = () => {
    const chart = canvas.querySelector(".chart");
    if (!chart) return;
    chart.style.zoom = "1";
    const width = chart.getBoundingClientRect().width;
    setZoom(canvas, Math.min(1, (canvas.clientWidth - 48) / width));
  };
  return el("div", { class: "zoombar", role: "group", "aria-label": "Zoom" },
    button(icon("minus", 15), { class: "quiet icon", "aria-label": "Zoom out", title: "Zoom out", onclick: step(false) }),
    el("span", { class: "level", "aria-live": "polite" }, Math.round(draft.zoom * 100) + "%"),
    button(icon("plus", 15), { class: "quiet icon", "aria-label": "Zoom in", title: "Zoom in", onclick: step(true) }),
    button(icon("fit", 15), { class: "quiet icon", "aria-label": "Fit to width", title: "Fit the workflow to the width", onclick: fit }));
}

// ---- A workflow run

// What was typed into an answer box, kept across redraws.
const typedAnswers = new Map();

// answerBox answers an ask step: a button for each option, or a text box.
function answerBox(path, step) {
  const send = (value) => () => api("POST", path + "/answer", { step: step.id, answer: value });
  if (step.options && step.options.length) {
    return el("div", { class: "actions" }, step.options.map((o) => decision(button(o, { class: "primary" }), send(o))));
  }
  const key = path + "/" + step.id + "/" + step.position;
  const box = area(3, "Your answer");
  box.setAttribute("aria-label", "Your answer");
  box.value = typedAnswers.get(key) || "";
  box.addEventListener("input", () => typedAnswers.set(key, box.value));
  const go = act(button("Send answer", { class: "primary" }), async () => {
    if (!box.value.trim()) throw new Error("Write an answer first.");
    await send(box.value)();
    typedAnswers.delete(key);
  });
  return el("div", { class: "answer" }, box, el("div", { class: "actions" }, go));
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
  const stepsDone = run.steps.filter((s) => s.state === "DONE").length;
  draw(detail, [run, pending], () => el("div", { class: "page broad" },
    el("div", { class: "pagehead" }, el("h1", {}, run.name),
      pill(run.steps.some((s) => s.type === "ask" && s.state === "WAITING_FOR_APPROVAL") ? "NEEDS_ANSWER" : run.state), el("span", { class: "grow" }),
      el("a", { class: "button", href: "#workflows/" + run.workflow_id }, "Edit or run again"),
      !finished(run.state) && act(button("Cancel", { class: "danger" }), () => api("POST", path + "/cancel"))),
    el("div", { class: "runmeta" },
      run.trigger ? el("span", {}, "Started by its trigger " + run.trigger)
        : run.parent_run_id ? el("span", {}, "Started by a step of ", el("a", { href: "#workflows/" + run.parent_run_id }, "another run"))
          : el("span", {}, "Started by hand"),
      el("span", {}, ago(run.created_at))),
    el("div", { class: "runlayout" }, el("div", { class: "main" },
    el("div", { class: "you" }, run.input),
    run.error && el("div", { class: "card" }, el("pre", {}, run.error)),
    el("div", { class: "flow" }, run.steps.map((step, i) => {
      const answer = (value) => () => api("POST", path + "/decision", { step: step.id, decision: value });
      const waiting = step.state === "WAITING_FOR_APPROVAL";
      const asking = waiting && step.type === "ask";
      const stuck = waiting || step.execution_state === "WAITING_FOR_APPROVAL" || step.execution_state === "RECOVERY_REQUIRED";
      return el("div", { class: "step " + step.type + (stuck ? " waiting" : "") + (step.state === "FAILED" ? " failed" : "") },
        el("span", { class: "chip-ico rail " + categoryOf(step.type), title: step.type }, icon(step.type, 15)),
        el("div", { class: "stephead" }, el("span", { class: "number" }, String(i + 1)), el("strong", {}, step.id),
          step.block && el("span", { class: "muted" }, step.block),
          pill(asking ? "NEEDS_ANSWER" : step.execution_state || step.child_state || step.state), el("span", { class: "grow" }),
          step.execution_id && el("a", { href: "#runs/" + step.execution_id }, "Details"),
          step.child_run_id && el("a", { href: "#workflows/" + step.child_run_id }, "Open its run")),
        step.state === "SLEEPING" && step.wake_at && el("p", { class: "muted" }, "Sleeping until " + new Date(step.wake_at).toLocaleString()),
        step.error && el("p", { class: "muted" }, step.error),
        (step.type === "approval" || step.type === "ask") && step.prompt && el("pre", {}, step.prompt),
        asking && answerBox(path, step),
        step.type === "ask" && !waiting && step.output && el("p", {}, "Answer: ", el("strong", {}, step.output)),
        waiting && !asking && el("div", { class: "actions" },
          decision(button("Approve", { class: "primary" }), answer("approve")),
          decision(button("Deny"), answer("deny"))),
        (pending[step.position] || []).map(approvalCard),
        step.execution_state === "RECOVERY_REQUIRED" && el("p", {}, "Open Details to say what happened."),
        step.type === "agent" && step.output && markdown(step.output),
        (step.type === "tool" || step.type === "workflow") && step.output && el("pre", {}, step.output));
    })),
    variables.length ? folding(run.id + "-variables", { class: "more" }, "Variables",
      el("table", { class: "events" }, variables.map(([name, value]) => el("tr", {}, el("td", {}, name), el("td", {}, value))))) : null),
    sideCard("Details", [
      ["Status", pill(run.state)],
      ["Workflow", el("a", { href: "#workflows/" + run.workflow_id }, run.name)],
      ["Started by", run.trigger ? "trigger " + run.trigger : run.parent_run_id ? "another run" : "hand"],
      ["Started", new Date(run.created_at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })],
      [finished(run.state) ? "Took" : "Going for", tookOrGoing(run.created_at, run.updated_at, finished(run.state))],
      ["Steps done", stepsDone + " of " + run.steps.length],
      ["Run", idWithCopy(run.id)],
    ]))));
  tickElapsed(detail);
}

// ---- The index: every workflow as a card

// The kind of a step (action, control, or blocking), for its colour.
const categoryOf = (type) => (kinds || []).find((k) => k.type === type)?.category || "control";

// A trigger's icon and name, for marks in the list and on cards.
const TRIGGER_LOOKS = { timer: ["clock", "Timer"], webhook: ["webhook", "Webhook"], folder: ["folder", "Folder watch"] };
const triggerLook = (t) => TRIGGER_LOOKS[t.type] || TRIGGER_LOOKS.timer;
const triggerMarks = (triggers) => [...new Set(triggers.filter((t) => t.enabled).map((t) => t.type))]
  .map((type) => { const [name, title] = triggerLook({ type }); return el("span", { class: "mark", title, "aria-label": title }, icon(name, 13)); });

// The first steps of a workflow, as their icons.
function chain(steps) {
  const shown = steps.slice(0, 8);
  return el("div", { class: "chain", "aria-label": steps.map((s) => s.id).join(", then ") },
    shown.flatMap((s, i) => [i > 0 && el("span", { class: "link" }),
      el("span", { class: "chip-ico " + categoryOf(s.type), title: s.id }, icon(s.type, 13))]),
    steps.length > shown.length && el("span", { class: "muted" }, "+" + (steps.length - shown.length)));
}

function overview(workflows, runs, stats) {
  if (!workflows.length) {
    return el("div", { class: "page" }, el("div", { class: "empty" }, el("div", { class: "art" }, icon("workflow", 26)),
      el("h2", {}, "Workflows"),
      el("p", {}, "Chain agents into steps, branch, repeat, wait, and stop for your approval wherever you like."),
      el("div", { class: "actions" }, el("a", { class: "button primary", href: "#workflows/new" }, "Build a workflow"))));
  }
  return el("div", { class: "page broad" },
    pageTitle("workflow", "workflow", "Workflows", [fact(workflows.length, workflows.length === 1 ? "workflow" : "workflows"),
      fact(workflows.reduce((n, w) => n + w.triggers.filter((t) => t.enabled).length, 0), "triggers on"),
      fact(stats.workflows.reduce((n, s) => n + s.runs, 0), "runs in 30 days")],
      el("a", { class: "button primary", href: "#workflows/new" }, "Build a workflow")),
    el("div", { class: "grid" }, workflows.map((w) => {
      const last = runs.find((r) => r.workflow_id === w.id);
      const on = w.triggers.filter((t) => t.enabled);
      return el("div", { class: "card wfcard link", onclick: (e) => { if (!e.target.closest("a, button")) location.hash = "workflows/" + w.id; } },
        el("div", { class: "agenthead" }, el("span", { class: "tint workflow" }, icon("workflow", 17)),
          el("div", {}, el("h2", {}, el("a", { href: "#workflows/" + w.id }, w.name)),
            el("div", { class: "muted" }, w.steps.length + (w.steps.length === 1 ? " step" : " steps") + " · version " + w.version))),
        chain(w.steps),
        el("div", { class: "starts" }, on.length
          ? on.map((t) => el("span", { class: "chip" }, icon(triggerLook(t)[0], 12), describeTrigger(t).replace(/^./, (c) => c.toUpperCase())))
          : el("span", { class: "chip" }, icon("start", 12), "By hand")),
        (() => {
          const s = stats.workflows.find((x) => x.name === w.name);
          return el("div", { class: "usage" }, s ? [strip(s.recent),
            el("span", { class: "muted" }, s.runs + (s.runs === 1 ? " run" : " runs") + " · " + share(s.done, s.failed) + " done")]
            : el("span", { class: "muted" }, "No runs in the last 30 days"));
        })(),
        el("div", { class: "actions" }, el("a", { class: "button", href: "#workflows/" + w.id }, "Open"),
          el("span", { class: "grow" }),
          last ? el("span", { class: "meta" }, pill(last.state), ago(last.created_at)) : el("span", { class: "meta" }, "Not run yet")));
    })));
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
  draw(list, [workflows.map((w) => [w.id, w.triggers.filter((t) => t.enabled).map((t) => t.type)]),
    runs.map((r) => [r.id, r.state, ago(r.created_at)])], () => [
    el("a", { class: "button primary wideb", href: "#workflows/new" }, icon("plus", 15), "New workflow"),
    workflows.length ? el("div", { class: "listhead" }, "Saved") : null,
    ...workflows.map((w) =>
      el("a", { class: "item" + (w.id === id ? " on" : ""), href: "#workflows/" + w.id },
        el("div", { class: "title" }, el("span", { class: "name" }, w.name), triggerMarks(w.triggers)),
        el("div", { class: "meta" }, w.steps.map((s) => s.id).join(" → ")))),
    runs.length ? el("div", { class: "listhead" }, "Runs") : null,
    runs.length ? filterBar("flowruns") : null,
    ...runs.map((r) =>
      el("a", {
        class: "item" + (r.id === id ? " on" : ""), href: "#workflows/" + r.id,
        "data-state": r.state, "data-text": (r.input + " " + r.name + " " + (r.trigger || "") + " " + r.state).toLowerCase(),
      },
      el("div", { class: "title" }, r.input),
      el("div", { class: "meta" }, dot(r.state), r.name + (r.trigger ? " · by " + r.trigger : "") + (r.parent_run_id ? " · inside another" : "") + " · " + ago(r.created_at)))),
    nothingMatches(),
  ]);
  applyFilter("flowruns", cursor);

  if (id.startsWith("run_")) return showWorkflowRun(id);
  const definition = workflows.find((w) => w.id === id);
  if (id !== "new" && !definition) {
    closePicker();
    const stats = await api("GET", "/v1/stats");
    if (route().id !== id) return;
    return draw(detail, ["none", workflows.map((w) => [w.id, w.name, w.steps.length]), runs.map((r) => [r.id, r.state]), stats.workflows],
      () => overview(workflows, runs, stats));
  }
  if (!draft || draft.key !== id) {
    closePicker();
    draft = newDraft(id, definition);
  }
  // What the saved triggers have done, kept current with the rest of the page.
  const activity = definition && definition.triggers.length
    ? (await api("GET", "/v1/workflows/" + enc(definition.id) + "/timers")).timers : [];
  const versions = definition ? (await api("GET", "/v1/workflows/" + enc(definition.id) + "/versions")).workflows : [];
  if (route().id !== id) return;
  draw(detail, [draft.version, agentList.map((a) => [a.id, a.tools]), workflows.map((w) => w.name), activity, versions.map((v) => v.id)],
    () => editor(agentList, kinds, workflows, activity, versions, definition));
  // The canvas and the settings scroll on their own; keep where they were.
  const canvas = detail.querySelector(".canvas"), inspector = detail.querySelector(".inspector");
  if (canvas && canvas.scrollTop !== draft.scroll.canvas) canvas.scrollTop = draft.scroll.canvas;
  if (inspector && inspector.scrollTop !== draft.scroll.inspector) inspector.scrollTop = draft.scroll.inspector;
}
