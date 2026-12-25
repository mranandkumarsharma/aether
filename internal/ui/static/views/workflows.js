// The Workflows screen: every workflow and every run; a workflow's own page
// (what it does, its runs, its versions); the builder behind Edit (a flow on a
// canvas, with the settings of what is selected beside it); and a run's page
// (its steps, and what triggered it).

import { button, el, empty, field, textBox, area } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { api as ownApi, canBuild, enc, isAdmin, setViewing, there, userName, viewing } from "../core/api.js";
import { act, decision, detail, draw, folding, forget, refresh, route } from "../core/page.js";
import { ago, finished, pill, runState } from "../parts/words.js";
import { agents as ownAgents } from "../parts/agents.js";
import { TEMPLATES } from "../parts/templates.js";
import { answerBox, approvalCard } from "../parts/approvals.js";
import { editorContext, newTrigger, stepFields, triggerActivity, triggerEditor, tryPanel } from "../parts/step-editor.js";
import { describeChanges, versionsPanel } from "../parts/versions.js";
import { readFile, saveFile } from "../parts/portable.js";
import { allSteps, copyStep, describeTrigger, freeStepId, fromDefinition, locate, names_, newStep, renameReferences, restoreSnapshot, snapshot, toDefinition } from "../parts/workflow-model.js";
import { flowchart, kindOf, refreshNode, refreshStart, summary } from "../parts/flow-canvas.js";
import { closePicker, openPicker } from "../parts/node-picker.js";
import { icon } from "../parts/icons.js";
import { duration, fact, idWithCopy, pageTitle, sideCard, strip, tickElapsed, tookOrGoing } from "../parts/activity.js";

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
    minutes: String(limits.max_minutes || ""), tokens: String(limits.max_tokens || ""), oneAtATime: !!limits.one_at_a_time,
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

const PRESET_NAMES = { http_request: "request", web_fetch: "page", notify: "notify", run_python: "code",
  reminders_add: "reminder", reminders_list: "reminders", calendar_add: "event", calendar_list: "calendar", calendar_update: "change", calendar_delete: "delete", calendar_free: "free",
  notes_add: "note", mail_draft: "email", mail_send: "send", mail_list: "inbox", mail_read: "mail", clipboard_copy: "copy", open_link: "open", speak: "say" };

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
  if (option.type === "together") {
    // It starts with two lanes, named so no other step has their names.
    for (let i = 0; i < 2; i++) step.body.push(newStep("lane", freeStepId([...draft.steps, step], "lane")));
  }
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

// Calls go to the account being looked at: an admin's own, or another's.
const api = (method, path, body) => ownApi(method, there(path), body);
const agents = () => ownAgents(there("/v1/agents"));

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
  const undo = el("input", { type: "checkbox", checked: step.undoing, "aria-label": "Undo if the run fails later" });
  undo.addEventListener("change", () => mutate(() => { step.undoing = undo.checked; }));
  const at = locate(draft.steps, step.uid);
  return el("div", { class: "panel step " + kind.category + " " + step.type },
    panelHead(kind.category, kind.icon, kind.name, kind.description),
    field("Step name (later steps use its answer as {{steps." + step.id + ".output}})", name),
    stepFields(context, step),
    (step.type === "agent" || step.type === "tool") && tryPanel(context, step),
    el("label", { class: "inline handler" }, handler, "If this step fails, run other steps instead (the error is {{vars.error}})"),
    ["agent", "tool", "workflow"].includes(step.type) && el("label", { class: "inline handler" }, undo,
      "If the run fails after this step, undo it with other steps (such as deleting what it made); undo steps run the latest first"),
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
    (() => {
      const one = el("input", { type: "checkbox", checked: draft.oneAtATime, "aria-label": "One run at a time" });
      one.addEventListener("change", () => { draft.oneAtATime = one.checked; });
      return el("label", { class: "inline" }, one, "One run at a time: a run started while another is going waits its turn (webhook calls too)");
    })(),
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
      if (t.type === "after") {
        out.workflow = t.workflow;
        if (t.on && t.on !== "done") out.on = t.on;
      } else if (t.type === "folder") {
        out.folder = t.folder.trim();
        if (t.pattern.trim()) out.pattern = t.pattern.trim();
      } else if (t.type === "mail") {
        if (t.from.trim()) out.from = t.from.trim();
        if (t.subject.trim()) out.subject = t.subject.trim();
        if (t.every.trim()) out.every = t.every.trim();
      } else if (t.type === "timer" && t.kind === "cron") {
        out.cron = t.cron.trim();
        if (t.zone.trim()) out.zone = t.zone.trim();
      } else if (t.type === "timer") {
        out.every = t.every.trim();
      }
      if (t.input && t.type !== "folder" && t.type !== "after" && t.type !== "mail") out.input = t.input;
      if (t.type === "timer" && t.missed === "skip") out.missed = "skip";
      if (t.enabled) out.enabled = true;
      return out;
    });
    const saved = await api("PUT", "/v1/workflows", { name: draft.name.trim(), params: names_(draft.params),
      limits: { max_minutes: Number(draft.minutes) || 0, max_tokens: Number(draft.tokens) || 0, ...(draft.oneAtATime ? { one_at_a_time: true } : {}) },
      steps: draft.steps.map(toDefinition), triggers });
    // Kept on the draft, since saving redraws the page.
    const history = [...draft.history, draft.lastSnap];
    draft = newDraft(saved.id, saved);
    draft.history = history;
    draft.saved = "Saved, version " + saved.version;
    if (location.hash === "#workflows/" + saved.id + "/edit") draft.version++;
    location.hash = "workflows/" + saved.id + "/edit";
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
    draft.id
      ? el("a", { class: "button quiet back", href: "#workflows/" + draft.id, title: "Back to the workflow" }, icon("back", 15), "Done")
      : el("a", { class: "button quiet back", href: "#workflows", title: "All workflows" }, icon("back", 15), "Workflows"),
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
        panelHead("trigger", "start", "Trigger", "How a run starts: by hand, and by any of these"),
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

// timeline draws when each step of a run started and how long it took, as
// bars along the run's time, to see which step was slow.
function timeline(run) {
  const timed = run.steps.filter((s) => s.started_at);
  if (timed.length < 2) return null;
  const start = new Date(timed[0].started_at).getTime();
  const end = Math.max(...timed.map((s) => new Date(s.finished_at || Date.now()).getTime()), start + 1);
  const rows = timed.map((s) => {
    const from = new Date(s.started_at).getTime(), to = new Date(s.finished_at || Date.now()).getTime();
    const bar = el("span", { class: "tbar " + (s.state === "FAILED" ? "failed" : s.finished_at ? "done" : "going") });
    bar.style.left = (100 * (from - start)) / (end - start) + "%";
    bar.style.width = Math.max(0.5, (100 * (to - from)) / (end - start)) + "%";
    return el("div", { class: "trow" }, el("span", { class: "tname" }, s.id), el("span", { class: "ttrack" }, bar),
      el("span", { class: "muted ttime" }, duration(to - from)));
  });
  return folding(run.id + "-timeline", { class: "more" }, "Timeline", el("div", { class: "timeline-bars" }, rows));
}

async function showWorkflowRun(id, sub) {
  const path = "/v1/workflow-runs/" + enc(id);
  const run = done.get(id) || (await api("GET", path));
  // A run that has only just started has no step records yet.
  run.steps = run.steps || [];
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
  const tab = sub === "trigger" ? "trigger" : "steps";
  const [byIcon, byWords] = startedBy(run);
  draw(detail, [run, pending, tab], () => el("div", { class: "page broad" },
    el("a", { class: "backlink", href: "#workflows/" + run.workflow_id + "/runs" }, icon("back", 14), "Runs of " + run.name),
    el("div", { class: "pagehead" }, el("h1", {}, run.name),
      pill(run.queued ? "QUEUED" : run.steps.some((s) => s.type === "ask" && s.state === "WAITING_FOR_APPROVAL") ? "NEEDS_ANSWER" : runState(run)), el("span", { class: "grow" }),
      el("a", { class: "button", href: "#workflows/" + run.workflow_id }, "Open the workflow"),
      !finished(run.state) && act(button("Cancel", { class: "danger" }), () => api("POST", path + "/cancel")),
      // A failed run may go on from its failed step, once what it needed is fixed.
      run.state === "FAILED" && act(button([icon("retry", 14), " Run again from the failed step"], { class: "primary",
        title: "The steps before it are not run again" }), async () => { done.delete(run.id); await api("POST", path + "/retry"); })),
    el("div", { class: "runmeta" },
      run.version ? el("span", {}, "Version " + run.version) : null,
      el("span", { class: "with-ico" }, icon(byIcon, 12), byWords),
      el("span", {}, ago(run.created_at))),
    pageTabs([["steps", "Steps", "#workflows/" + run.id, run.steps.length], ["trigger", "Trigger", "#workflows/" + run.id + "/trigger"]], tab),
    tab === "trigger" ? triggerTab(run) :
    el("div", { class: "runlayout" }, el("div", { class: "main" },
    el("div", { class: "you" }, run.input),
    run.queued && el("p", { class: "muted" }, "Waits its turn: this workflow runs one at a time, and an earlier run of it is still going."),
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
          step.started_at && el("span", { class: "steptime", title: "Started " + new Date(step.started_at).toLocaleString() },
            step.finished_at ? duration(new Date(step.finished_at) - new Date(step.started_at)) : tookOrGoing(step.started_at, null, false)),
          step.execution_id && el("a", { href: "#runs/" + step.execution_id }, "Details"),
          step.child_run_id && step.type !== "parallel" && el("a", { href: "#workflows/" + step.child_run_id }, "Open its run"),
          step.type === "parallel" && step.child_run_id && step.child_run_id.split(",").map((id, i) =>
            el("a", { href: "#workflows/" + id, class: "branchlink" }, "Branch " + (i + 1)))),
        step.state === "SLEEPING" && step.type !== "wait_url" && step.wake_at && el("p", { class: "muted" }, "Sleeping until " + new Date(step.wake_at).toLocaleString()),
        step.state === "SLEEPING" && step.type === "wait_url" && el("p", { class: "muted" },
          "Watching" + (step.wake_at ? "; next look at " + new Date(step.wake_at).toLocaleTimeString() : "") + "."),
        step.error && el("p", { class: "muted" }, step.error),
        (step.type === "approval" || step.type === "ask" || (step.type === "wait_url" && waiting)) && step.prompt && el("pre", {}, step.prompt),
        waiting && step.wake_at && el("p", { class: "muted" }, "Waits until " + new Date(step.wake_at).toLocaleString() +
          (step.type === "approval" ? "; then it counts as denied." : "; then it takes its default answer, or fails.")),
        asking && answerBox(path, step),
        step.type === "ask" && !waiting && step.output && el("p", {}, "Answer: ", el("strong", {}, step.output)),
        waiting && !asking && el("div", { class: "actions" },
          decision(button("Approve", { class: "primary" }), answer("approve")),
          decision(button("Deny"), answer("deny"))),
        (pending[step.position] || []).map(approvalCard),
        step.execution_state === "RECOVERY_REQUIRED" && el("p", {}, "Open Details to say what happened."),
        step.type === "agent" && step.output && markdown(step.output),
        step.type === "classify" && step.output && el("p", {}, "Kind: ", el("strong", {}, step.output)),
        step.type === "extract" && step.output && el("pre", {}, step.output),
        step.type === "wait_url" && step.state === "DONE" && step.output && el("pre", {}, step.output),
        step.type === "parallel" && step.output && el("ol", { class: "branches" }, JSON.parse(step.output).map((a) => el("li", {}, markdown(a)))),
        (step.type === "tool" || step.type === "workflow") && step.output && el("pre", {}, step.output));
    })),
    timeline(run),
    variables.length ? folding(run.id + "-variables", { class: "more" }, "Variables",
      el("table", { class: "events" }, variables.map(([name, value]) => el("tr", {}, el("td", {}, name), el("td", {}, value))))) : null),
    sideCard("Details", [
      ["Status", pill(runState(run))],
      ["Workflow", el("a", { href: "#workflows/" + run.workflow_id }, run.name)],
      ["Version", run.version ? String(run.version) : "–"],
      ["Started by", byWords],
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
const TRIGGER_LOOKS = { timer: ["clock", "Timer"], webhook: ["webhook", "Webhook"], folder: ["folder", "Folder watch"], after: ["workflow", "After another workflow"], mail: ["mail_list", "New mail"] };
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

// Tabs that are links, so each tab has an address of its own.
function pageTabs(items, current) {
  return el("nav", { class: "pagetabs", "aria-label": "Sections" }, items.map(([key, label, href, count]) =>
    el("a", { class: "pagetab" + (key === current ? " on" : ""), href, "aria-current": key === current ? "page" : false },
      label, count != null && el("span", { class: "n" }, String(count)))));
}

const capital = (text) => text.replace(/^./, (c) => c.toUpperCase());

// What started a run, as an icon and words.
function startedBy(run) {
  if (run.parent_run_id) return ["workflow", "A step of another run"];
  if (!run.trigger) return ["start", "By hand"];
  if (!run.trigger_spec) return ["start", "Trigger " + run.trigger + ", since removed"];
  return [triggerLook(run.trigger_spec)[0], triggerLook(run.trigger_spec)[1]];
}

// What a run was given, named for what gave it.
function receivedAs(run) {
  if (run.parent_run_id) return "What the step gave it";
  const type = run.trigger_spec && run.trigger_spec.type;
  if (type === "folder") return "The new file";
  if (type === "mail") return "The new mail";
  if (type === "webhook") return "What the call sent";
  if (type === "timer") return "The input it gives each run";
  return "What was typed";
}

function triggerTab(run) {
  const t = run.trigger_spec;
  const [byIcon, byWords] = startedBy(run);
  const rows = [
    ["Started by", el("span", { class: "with-ico" }, icon(byIcon, 14), byWords)],
    t && ["Trigger", capital(describeTrigger(t))],
    run.trigger && ["Trigger ID", el("code", {}, run.trigger)],
    t && t.type === "timer" && ["Schedule", t.cron ? t.cron + (t.zone ? " (" + t.zone + ")" : " (this Mac's time)") : "every " + t.every],
    t && t.type === "folder" && ["Folder", el("code", {}, t.folder + (t.pattern ? "/" + t.pattern : ""))],
    t && t.type === "mail" && ["Mail", [t.from ? "from " + t.from : "from anyone", t.subject ? ", subject has " + t.subject : ""].join("")],
    run.parent_run_id && ["Started by run", el("a", { href: "#workflows/" + run.parent_run_id }, run.parent_run_id)],
    ["When", new Date(run.created_at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "medium" })],
    ["Workflow", el("a", { href: "#workflows/" + run.workflow_id }, run.name + (run.version ? " · version " + run.version : ""))],
    ["Run ID", idWithCopy(run.id)],
  ].filter(Boolean);
  return el("div", { class: "page-grid" },
    el("section", { class: "card" },
      el("div", { class: "cardhead" }, el("h2", {}, "What started this run")),
      el("dl", { class: "factlist" }, rows.map(([k, v]) => el("div", {}, el("dt", {}, k), el("dd", {}, v))))),
    el("section", { class: "card" },
      el("div", { class: "cardhead" }, el("h2", {}, receivedAs(run))),
      el("pre", { class: "received" }, run.input || "(nothing)")));
}

// A table of runs, newest first. withWorkflow adds a column naming each run's workflow.
function runsTable(runs, withWorkflow) {
  if (!runs.length) return el("p", { class: "muted pad" }, "No runs yet.");
  return el("table", { class: "data" },
    el("thead", {}, el("tr", {}, withWorkflow && el("th", {}, "Workflow"), el("th", {}, "Version"),
      el("th", {}, "Status"), el("th", {}, "Started by"), el("th", {}, "Input"), el("th", {}, "Started"), el("th", {}, "Took"))),
    el("tbody", {}, runs.map((r) => {
      const [byIcon, byWords] = startedBy(r);
      return el("tr", { class: "link", onclick: (e) => { if (!e.target.closest("a, button")) location.hash = "workflows/" + r.id; } },
        withWorkflow && el("td", {}, el("a", { href: "#workflows/" + r.workflow_id }, r.name)),
        el("td", {}, r.version ? "v" + r.version : "–"),
        el("td", {}, pill(runState(r))),
        el("td", {}, el("span", { class: "with-ico" }, icon(byIcon, 13), byWords)),
        el("td", { class: "clip", title: r.input }, r.input),
        el("td", { title: new Date(r.created_at).toLocaleString() }, ago(r.created_at)),
        el("td", {}, tookOrGoing(r.created_at, r.updated_at, finished(r.state))));
    })));
}

// Every workflow, as rows to scan: what it does, what starts it, how it went.
// Its runs are in History, under Workflow runs.
// Templates as cards; one opens in the builder, with the first agent in it.
function templateCards(agentList) {
  return el("section", { class: "templates" },
    el("h3", {}, "Start from a template"),
    el("div", { class: "tgrid" }, TEMPLATES.map((t) => {
      const card = button("", { class: "tcard", "data-template": t.key });
      card.append(el("span", { class: "tint workflow" }, icon(t.icon, 16)),
        el("span", { class: "words" }, el("strong", {}, t.title), el("span", { class: "muted" }, t.about)));
      card.addEventListener("click", () => openAsNew(t.make(agentList[0] ? agentList[0].name : "", agentList),
        "From the template “" + t.title + "”. Check each step's agent and words, then save." +
        (t.make("").triggers.length ? " Its trigger is off until you switch it on." : "")));
      return card;
    })));
}

async function workflowIndex(workflows) {
  // Another account's numbers are its own, not shown here.
  const [{ runs }, stats, agentList, people] = await Promise.all([api("GET", "/v1/workflow-runs?summary=true&limit=100"),
    viewing() ? { workflows: [] } : api("GET", "/v1/stats"), agents(), isAdmin() ? ownApi("GET", "/v1/users").catch(() => ({ users: [] })) : { users: [] }]);
  if (route().view !== "workflows" || route().id) return;
  draw(detail, ["wf-index", agentList.map((a) => a.name), workflows.map((w) => [w.id, w.version, w.triggers.filter((t) => t.enabled).length]),
    runs.map((r) => [r.id, runState(r), ago(r.created_at)]), stats.workflows, viewing(), people.users.map((u) => u.name)], () => {
    const head = pageTitle("workflow", "workflow", viewing() ? viewing() + "'s workflows" : "Workflows", [fact(workflows.length, workflows.length === 1 ? "workflow" : "workflows"),
      fact(workflows.reduce((n, w) => n + w.triggers.filter((t) => t.enabled).length, 0), "triggers on"),
      fact(stats.workflows.reduce((n, s) => n + s.runs, 0), "runs in 30 days")],
      accountPicker(people.users),
      runs.length > 0 && !viewing() && el("a", { class: "button", href: "#runs/workflows" }, "Runs"),
      el("a", { class: "button primary", href: "#workflows/new" }, icon("plus", 14), "New workflow"));
    if (!workflows.length) {
      return el("div", { class: "page" }, head, el("div", { class: "empty" }, el("div", { class: "art" }, icon("workflow", 26)),
        el("h2", {}, "No workflows yet"),
        el("p", {}, "Chain agents into steps, branch, repeat, wait, and stop for your approval wherever you like."),
        el("div", { class: "actions" }, el("a", { class: "button", href: "#workflows/new" }, "Build a workflow"),
          runs.length > 0 && el("a", { class: "button quiet", href: "#runs/workflows" }, "Earlier runs"))), templateCards(agentList));
    }
    return el("div", { class: "page" }, head,
      el("section", { class: "card flush wflist" }, workflows.map((w) => {
        const last = runs.find((r) => r.name === w.name);
        const s = stats.workflows.find((x) => x.name === w.name);
        const on = w.triggers.filter((t) => t.enabled);
        const steps = w.steps.length;
        return el("div", { class: "wfrow", onclick: (e) => { if (!e.target.closest("a, button")) location.hash = "workflows/" + w.id; } },
          el("span", { class: "tint workflow" }, icon("workflow", 16)),
          el("div", { class: "words" },
            el("a", { class: "strong", href: "#workflows/" + w.id }, w.name),
            el("div", { class: "sub" }, chain(w.steps), el("span", { class: "muted" }, steps + (steps === 1 ? " step" : " steps"))),
            el("div", { class: "starts" }, el("span", { class: "chip" }, icon("start", 12), "By hand"),
              on.map((t) => el("span", { class: "chip" }, icon(triggerLook(t)[0], 12), capital(describeTrigger(t)))))),
          el("div", { class: "lastrun" }, last ? [pill(runState(last)), el("span", { class: "muted" }, ago(last.created_at))] : el("span", { class: "muted" }, "Not run yet"),
            s && el("div", { class: "usage" }, strip(s.recent), el("span", { class: "muted" }, s.runs + (s.runs === 1 ? " run" : " runs") + ", 30 days"))));
      })), templateCards(agentList));
  });
}

// The steps of a workflow as an outline, after its trigger: what it does,
// without the editor around it.
const BRANCHES = [["then", "If yes"], ["else", "If no"], ["body", "Each time"], ["on_error", "If it fails"], ["undo", "Undo, if the run fails later"]];
// An approval's else block runs when it is denied.
const branchLabel = (s, key, label) => (s.type === "approval" && key === "else" ? "If denied"
  : s.type === "together" && key === "body" ? "Lanes, side by side" : s.type === "lane" && key === "body" ? "Lane " + s.id : label);

function stepOutline(ctx, steps) {
  return el("ol", { class: "osteps" }, steps.map((s) => {
    const k = kindOf(ctx, s);
    const branches = [
      ...BRANCHES.filter(([key]) => (s[key] || []).length).map(([key, label]) => [branchLabel(s, key, label), s[key]]),
      ...(s.cases || []).filter((c) => (c.steps || []).length).map((c) => ["When " + (c.match || "nothing else matches"), c.steps]),
    ];
    return el("li", {},
      el("div", { class: "onode" }, el("span", { class: "chip-ico " + k.category }, icon(k.icon, 14)),
        el("div", { class: "what" }, el("div", {}, el("strong", {}, s.id), el("span", { class: "muted" }, " · " + k.name)),
          el("div", { class: "summary" }, summary(s) || "Not set up yet"))),
      branches.map(([label, list]) => el("div", { class: "obranch" }, el("div", { class: "olabel" }, label), stepOutline(ctx, list))));
  }));
}

function outline(definition) {
  const steps = definition.steps.map(fromDefinition);
  return el("div", { class: "outline" },
    el("div", { class: "onode trigger" }, el("span", { class: "chip-ico trigger" }, icon("start", 14)),
      el("div", { class: "what" }, el("div", {}, el("strong", {}, "Trigger"), el("span", { class: "muted" }, " · how a run starts")),
        el("div", { class: "starts" }, el("span", { class: "chip" }, icon("start", 12), "By hand"),
          definition.triggers.map((t) => el("span", { class: "chip" + (t.enabled ? "" : " off"), title: t.enabled ? "On" : "Off" },
            icon(triggerLook(t)[0], 12), capital(describeTrigger(t)) + (t.enabled ? "" : " · off")))))),
    stepOutline({ kinds: kinds || [] }, steps));
}

function versionsTable(versions) {
  return el("table", { class: "data" },
    el("thead", {}, el("tr", {}, el("th", {}, "Version"), el("th", {}, "ID"), el("th", {}, "Saved"), el("th", {}, "What changed"))),
    el("tbody", {}, versions.map((v, i) => el("tr", {},
      el("td", {}, el("strong", {}, "v" + v.version), i === 0 && el("span", { class: "chip current" }, "current")),
      el("td", {}, idWithCopy(v.id)),
      el("td", { title: new Date(v.created_at).toLocaleString() }, ago(v.created_at)),
      el("td", {}, el("ul", { class: "changes" }, describeChanges(versions[i + 1], v).map((line) => el("li", {}, line))))))));
}

// A workflow's own page: what it does, its runs, and its versions. Editing is
// one click away, behind Edit.
async function showWorkflow(id, sub, workflows) {
  const definition = workflows.find((w) => w.id === id);
  if (!definition) {
    // The ID of an earlier version opens the workflow as it is now.
    let versions = [];
    try { versions = (await api("GET", "/v1/workflows/" + enc(id) + "/versions")).workflows; } catch { /* deleted */ }
    // You may have gone elsewhere while that loaded: never pull you back.
    if (route().view !== "workflows" || route().id !== id) return;
    const current = versions.length && workflows.find((w) => w.name === versions[0].name);
    if (current) {
      location.replace("#workflows/" + current.id + (sub ? "/" + sub : ""));
      return;
    }
    return draw(detail, ["wf-gone", id], () => el("div", { class: "page" },
      empty("This workflow was deleted", "Its runs are kept.", el("a", { class: "button", href: "#runs/workflows" }, "All runs"))));
  }
  const tab = sub === "runs" || sub === "versions" ? sub : "overview";
  const [{ runs }, { workflows: versions }] = await Promise.all([
    api("GET", "/v1/workflow-runs?summary=true&limit=100&workflow=" + enc(definition.name)),
    api("GET", "/v1/workflows/" + enc(id) + "/versions")]);
  if (route().view !== "workflows" || route().id !== id || (route().sub || "") !== (sub || "")) return;
  const last = runs[0];
  draw(detail, ["wf-view", tab, definition, runs.map((r) => [r.id, runState(r), r.updated_at]), versions.map((v) => v.id)], () => el("div", { class: "page broad" },
    el("a", { class: "backlink", href: "#workflows" }, icon("back", 14), "All workflows"),
    pageTitle("workflow", "workflow", definition.name,
      [fact("v" + definition.version, "current version"), fact(definition.steps.length, definition.steps.length === 1 ? "step" : "steps"),
        fact(runs.length, runs.length === 1 ? "run" : "runs")],
      el("a", { class: "button primary", href: "#workflows/" + definition.id + "/edit" }, "Edit")),
    pageTabs([["overview", "Overview", "#workflows/" + id], ["runs", "Runs", "#workflows/" + id + "/runs", runs.length],
      ["versions", "Versions", "#workflows/" + id + "/versions", versions.length]], tab),
    tab === "runs" ? el("section", { class: "card flush" }, runsTable(runs, false))
      : tab === "versions" ? el("section", { class: "card flush" }, versionsTable(versions))
        : el("div", { class: "runlayout" },
          el("div", { class: "main" }, startBox(definition.id), el("section", { class: "card" }, outline(definition))),
          sideCard("Details", [
            ["Version", "v" + definition.version],
            ["Saved", ago(definition.created_at)],
            ["Steps", String(definition.steps.length)],
            ["Triggers on", String(definition.triggers.filter((t) => t.enabled).length)],
            ["Last run", last ? el("a", { href: "#workflows/" + last.id }, pill(runState(last))) : "–"],
            ["Time limit", definition.limits.max_minutes ? definition.limits.max_minutes + " min" : "–"],
            ["Token limit", definition.limits.max_tokens ? String(definition.limits.max_tokens) : "–"],
            ["Params", definition.params.length ? definition.params.join(", ") : "–"],
            ["ID", idWithCopy(definition.id)],
          ]))));
}

export async function showWorkflows(id) {
  const sub = route().sub;
  const [{ workflows }, agentList] = await Promise.all([api("GET", "/v1/workflows"), agents()]);
  if (!kinds) kinds = (await api("GET", "/v1/workflow-nodes")).nodes;
  // The address may have changed while this was loading, such as when a save
  // moves from "new" to the saved workflow. What was loaded is then stale, and
  // using it would replace the draft that the new address shows. Another
  // screen may also have been opened meanwhile.
  if (route().view !== "workflows" || route().id !== id) return;
  if (id === "" || id === "runs") {
    closePicker();
    // The runs of every workflow are in History now.
    if (id === "runs") {
      location.replace("#runs/workflows");
      return;
    }
    return workflowIndex(workflows);
  }
  if (id.startsWith("run_")) return showWorkflowRun(id, sub);
  if (id !== "new" && sub !== "edit") {
    closePicker();
    return showWorkflow(id, sub, workflows);
  }
  const definition = workflows.find((w) => w.id === id);
  if (id !== "new" && !definition) {
    location.replace("#workflows/" + id);
    return;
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

// accountPicker lets an admin look at another account's workflows: see,
// change and remove them, and see their runs. Running them stays with the
// account. Only admins have more than one account to pick.
function accountPicker(users) {
  const others = users.filter((u) => u.name !== userName() && !u.disabled);
  if (!isAdmin() || !others.length) return null;
  const pick = el("select", { "aria-label": "Whose workflows" },
    el("option", { value: "" }, "My workflows"), others.map((u) => el("option", { value: u.name }, u.name + "'s workflows")));
  pick.value = viewing();
  pick.addEventListener("change", () => { setViewing(pick.value); forget(detail); refresh(); });
  return pick;
}
