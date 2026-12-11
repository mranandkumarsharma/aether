// The builder's cards for steps, and the blocks of steps inside them.

import { area, button, el, field, filled, textBox } from "../core/dom.js";
import { api } from "../core/api.js";
import { act } from "../core/page.js";
import { modelName } from "./words.js";
import { COMPARISONS, freeStepId, isUnary, newStep, names_, references, renameReferences, scopes, toDefinition } from "./workflow-model.js";

const MAX_CONDITIONS = 10;

// bound is a text box that writes straight into an object.
function bound(node, target, key) {
  node.value = target[key];
  node.addEventListener("input", () => { target[key] = node.value; });
  return node;
}

const PLACEHOLDER = /\{\{\s*(input|steps\.([A-Za-z0-9_-]+)\.output|vars\.([a-z][a-z0-9_]*))[^}]*\}\}/g;

// tryPanel lets one agent or tool step be run alone. A step refers to the run's
// input, earlier answers, and variables, which do not exist yet, so the panel asks
// for a sample of each one the step uses. The run is an ordinary one, with the
// agent's permissions and approvals; nothing is saved.
function tryPanel(ctx, step) {
  const open = el("button", { class: "quiet", type: "button", "aria-expanded": String(!!step.trying) }, "Try this step");
  open.addEventListener("click", () => { step.trying = !step.trying; ctx.changed(); });
  if (!step.trying) return el("div", { class: "try" }, open);

  const sample = (step.sample ||= { input: "", outputs: {}, vars: {} });
  const used = { input: false, outputs: new Set(), vars: new Set() };
  for (const [, , output, variable] of String(step.type === "agent" ? step.input : step.arguments).matchAll(PLACEHOLDER)) {
    if (output) used.outputs.add(output);
    else if (variable) used.vars.add(variable);
    else used.input = true;
  }
  const box = (target, key, label) => {
    target[key] ??= "";
    const node = bound(area(2, ""), target, key);
    node.setAttribute("aria-label", label);
    return field(label, node);
  };
  const run = act(button("Run this step", { class: "primary" }), async () => {
    const x = await api("POST", "/v1/workflow-test", { step: toDefinition(step), sample });
    step.trial = x.id;
    ctx.changed();
  });
  return el("div", { class: "try card" }, open,
    el("p", { class: "muted" }, "Runs only this step, as an ordinary run with the agent's own permissions. It asks for the same approvals, and nothing is saved. Fill in what it would have got from the rest of the workflow."),
    used.input && box(sample, "input", "Sample workflow input"),
    [...used.outputs].map((id) => box(sample.outputs, id, "Sample answer of " + id)),
    [...used.vars].map((name) => box(sample.vars, name, "Sample value of " + name)),
    !used.input && !used.outputs.size && !used.vars.size && el("p", { class: "muted" }, "It uses nothing from the rest of the workflow."),
    el("div", { class: "actions" }, run,
      step.trial && el("a", { href: "#runs/" + step.trial }, "Started. Open the run to see what happened")));
}

// A menu that puts a value of the run into a text box, where the cursor is.
function picker(ctx, step, box, target, key) {
  const options = references(ctx.scopes.get(step));
  const select = el("select", { class: "picker", "aria-label": "Insert a value" },
    el("option", { value: "" }, "＋ value"), options.map(([label, value]) => el("option", { value }, label)));
  select.addEventListener("change", () => {
    if (!select.value) return;
    const at = box.selectionStart ?? box.value.length;
    box.setRangeText(select.value, at, box.selectionEnd ?? at, "end");
    target[key] = box.value;
    select.value = "";
    box.focus();
  });
  return select;
}

// text is a text field with its picker.
function text(ctx, step, target, key, label, rows) {
  const box = bound(rows ? area(rows, "") : textBox(""), target, key);
  return field(label, el("div", { class: "withpicker" }, box, picker(ctx, step, box, target, key)));
}

function conditionEditor(ctx, step) {
  const mode = el("select", { "aria-label": "How many must hold" },
    el("option", { value: "all" }, "All of these hold"), el("option", { value: "any" }, "Any of these holds"));
  mode.value = step.mode;
  mode.addEventListener("change", () => { step.mode = mode.value; });
  const rows = step.rows.map((row, i) => {
    const left = bound(textBox("value"), row, "left");
    const op = el("select", { "aria-label": "Comparison" }, COMPARISONS.map(([value, label]) => el("option", { value }, label)));
    op.value = row.op;
    op.addEventListener("change", () => { row.op = op.value; ctx.changed(); });
    const right = isUnary(row.op) ? null : bound(textBox("value"), row, "right");
    const ignore = el("input", { type: "checkbox", checked: row.ignore_case, "aria-label": "Ignore case" });
    ignore.addEventListener("change", () => { row.ignore_case = ignore.checked; });
    return el("div", { class: "comparison" }, left, picker(ctx, step, left, row, "left"), op,
      right, right && picker(ctx, step, right, row, "right"),
      el("label", { class: "inline" }, ignore, "ignore case"),
      button("✕", { class: "quiet danger", title: "Remove", disabled: step.rows.length === 1,
        onclick: () => { step.rows.splice(i, 1); ctx.changed(); } }));
  });
  return el("div", { class: "condition" }, mode, rows,
    step.rows.length < MAX_CONDITIONS && button("+ condition", { class: "quiet", onclick: () => {
      step.rows.push({ left: "", op: "equals", right: "", ignore_case: false });
      ctx.changed();
    } }));
}

// block is a list of steps inside another step, with a way to add more.
function block(ctx, title, steps, minimum = 0) {
  return el("div", { class: "block" },
    el("h4", {}, title),
    steps.length ? stepList(ctx, steps, minimum) : el("p", { class: "muted" }, "No steps yet."),
    addStep(ctx, steps));
}

// addStep is the control that adds a step to a list.
export function addStep(ctx, steps) {
  const select = el("select", { "aria-label": "Kind of step to add" });
  for (const category of ["action", "control", "blocking"]) {
    const group = ctx.kinds.filter((k) => k.category === category);
    if (group.length) {
      select.append(el("optgroup", { label: category[0].toUpperCase() + category.slice(1) },
        group.map((k) => el("option", { value: k.type, title: k.description }, k.name))));
    }
  }
  return el("div", { class: "addsteps" }, select, button("+ Add step", { onclick: () => {
    steps.push(newStep(select.value, freeStepId(ctx.draft.steps, select.value)));
    ctx.changed();
  } }));
}

// retryFields lets a step that failed without changing anything try again.
function retryFields(step) {
  const tries = bound(el("input", { type: "number", min: 0, max: 5, "aria-label": "Tries again" }), step, "retry_max");
  const pause = bound(el("input", { type: "text", placeholder: "10s", "aria-label": "Pause between tries" }), step, "retry_wait");
  return [el("div", { class: "two" },
    field("Tries again if it fails (0 to 5)", tries),
    field("Pause between tries, such as 30s", pause)),
  el("p", { class: "muted" }, "Only if the failed try changed nothing. Anything that may have changed something is never repeated.")];
}

function fieldsOf(ctx, step) {
  return [...fieldsFor(ctx, step), ...(step.type === "agent" || step.type === "tool" ? retryFields(step) : [])];
}

function fieldsFor(ctx, step) {
  switch (step.type) {
    case "agent": {
      const choose = el("select", { "aria-label": "Agent" }, el("option", { value: "" }, "Choose an agent…"),
        ctx.agents.map((a) => el("option", { value: a.name }, a.name + "  —  " + modelName(a.model))));
      choose.value = step.agent;
      choose.addEventListener("change", () => { step.agent = choose.value; });
      return [field("Agent", choose), text(ctx, step, step, "input", "Instruction", 3)];
    }
    case "tool": {
      const choose = el("select", { "aria-label": "Agent" }, el("option", { value: "" }, "Choose an agent…"),
        ctx.agents.map((a) => el("option", { value: a.name }, a.name)));
      choose.value = step.agent;
      choose.addEventListener("change", () => {
        step.agent = choose.value;
        step.tool = "";
        ctx.changed();
      });
      const owner = ctx.agents.find((a) => a.name === step.agent);
      const tools = owner ? owner.tools : [];
      const pick = el("select", { "aria-label": "Tool", disabled: !tools.length },
        el("option", { value: "" }, tools.length ? "Choose a tool…" : "Choose an agent first"),
        tools.map((t) => el("option", { value: t }, t)));
      pick.value = step.tool;
      pick.addEventListener("change", () => { step.tool = pick.value; });
      return [el("div", { class: "two" }, field("Agent whose permissions it uses", choose), field("Tool", pick)),
        text(ctx, step, step, "arguments", "Arguments, a JSON object. Text in quotes may use values", 4),
        el("p", { class: "muted" }, "Runs without a model. Anything that changes something asks you first, as it would for the agent.")];
    }
    case "workflow": {
      const own = ctx.draft.name.trim();
      const choose = el("select", { "aria-label": "Workflow to run" }, el("option", { value: "" }, "Choose a workflow…"),
        ctx.workflows.filter((w) => w.name !== own).map((w) => el("option", { value: w.name }, w.name)));
      choose.value = step.workflow;
      choose.addEventListener("change", () => { step.workflow = choose.value; });
      return [field("Workflow", choose), text(ctx, step, step, "input", "Input for it", 3),
        text(ctx, step, step, "with", "Values for its params, one per line as name = value", 2),
        field("Variables to take back, separated by commas", bound(textBox("greeting, count"), step, "returns")),
        el("p", { class: "muted" }, "Runs as a run of its own, which you can open, and waits for it. It uses the newest saved version, and its last answer is this step's answer.")];
    }
    case "approval":
      return [text(ctx, step, step, "message", "Question for you", 3)];
    case "fail":
      return [text(ctx, step, step, "message", "Why it stops", 2)];
    case "set_variable": {
      const kind = el("select", { "aria-label": "Kind of value" },
        ["text", "number", "boolean", "json"].map((k) => el("option", { value: k }, k)));
      kind.value = step.value_type;
      kind.addEventListener("change", () => { step.value_type = kind.value; });
      return [el("div", { class: "two" }, field("Name", bound(textBox("status"), step, "name")), field("Kind of value", kind)),
        text(ctx, step, step, "value", "Value", 2)];
    }
    case "if_else":
      return [field("When", conditionEditor(ctx, step)), block(ctx, "Then", step.then), block(ctx, "Otherwise", step.else)];
    case "while": {
      const limit = bound(el("input", { type: "number", min: 1, max: 100 }), step, "max_iterations");
      return [field("While", conditionEditor(ctx, step)), field("At most this many times (up to 100)", limit),
        block(ctx, "Repeat", step.body)];
    }
    case "for_each": {
      const format = el("select", { "aria-label": "How the list is written" },
        el("option", { value: "lines" }, "One item on each line"), el("option", { value: "json" }, "A JSON list"));
      format.value = step.format;
      format.addEventListener("change", () => { step.format = format.value; });
      const names = (step.as || "item");
      return [text(ctx, step, step, "items", "List", 3), el("div", { class: "two" }, field("The list is written as", format),
        field("Each item is called (and " + names + "_index is its position)", bound(textBox("item"), step, "as"))),
        block(ctx, "For each item", step.body)];
    }
    case "sleep_for":
      return [field("For how long, such as 30m or 2h", bound(textBox("5m"), step, "duration"))];
    case "sleep_until":
      return [text(ctx, step, step, "until", "Until, such as 2026-12-25T09:00:00Z")];
    default:
      return [el("p", { class: "muted" }, "Ends the run here, as a success.")];
  }
}

function stepCard(ctx, steps, index, minimum) {
  const step = steps[index];
  const kind = ctx.kinds.find((k) => k.type === step.type) || { name: step.type, category: "control" };
  const name = filled(el("input", { type: "text", class: "stepname", "aria-label": "Step name" }), step.id);
  name.addEventListener("change", () => {
    const next = name.value.trim();
    if (next !== step.id) {
      renameReferences(ctx.draft.steps, step.id, next);
      step.id = next;
    }
    ctx.changed();
  });
  const move = (by) => () => {
    const [moved] = steps.splice(index, 1);
    steps.splice(index + by, 0, moved);
    ctx.changed();
  };
  const handler = el("input", { type: "checkbox", checked: step.handler, "aria-label": "Handle a failure" });
  handler.addEventListener("change", () => { step.handler = handler.checked; ctx.changed(); });
  return el("div", { class: "step " + kind.category + " " + step.type },
    el("div", { class: "stephead" },
      el("span", { class: "number" }, String(index + 1)), name,
      el("span", { class: "pill" + (kind.category === "blocking" ? " wait" : "") }, kind.name),
      el("span", { class: "grow" }),
      button("↑", { class: "quiet", title: "Move up", disabled: index === 0, onclick: move(-1) }),
      button("↓", { class: "quiet", title: "Move down", disabled: index === steps.length - 1, onclick: move(1) }),
      button("✕", { class: "quiet danger", title: "Remove step", disabled: steps.length <= minimum,
        onclick: () => { steps.splice(index, 1); ctx.changed(); } })),
    fieldsOf(ctx, step),
    (step.type === "agent" || step.type === "tool") && tryPanel(ctx, step),
    el("label", { class: "inline handler" }, handler, "If this fails, do something else"),
    step.handler && block(ctx, "When it fails (the error is {{vars.error}})", step.on_error));
}

// stepList draws steps one after another. ctx holds what the cards need: the
// draft, the agents, the kinds of step, and what to do after a change.
export function stepList(ctx, steps, minimum = 0) {
  return el("div", { class: "flow" }, steps.map((_, i) => stepCard(ctx, steps, i, minimum)));
}

// editorContext prepares what the cards need for the draft as it is now.
export function editorContext(draft, agents, kinds, changed, workflows) {
  return { draft, agents, kinds, changed, workflows, scopes: scopes(draft.steps, names_(draft.params)) };
}

const MAX_TIMERS = 5;

const OUTCOMES = { STARTED: "started a run", SKIPPED: "waited", FAILED: "could not start a run" };

// timerActivity shows when each saved timer fires next, and what the timers did
// when they came due. Everything is text.
export function timerActivity(timers) {
  const events = timers.flatMap((t) => t.events.map((e) => ({ ...e, timer: t.id })))
    .sort((a, b) => new Date(b.at) - new Date(a.at)).slice(0, 20);
  return el("div", { class: "card timeractivity" },
    el("h3", {}, "Timer activity"),
    timers.map((t) => el("p", { class: "muted" }, t.id + ": " + (!t.enabled ? "switched off"
      : t.next_at ? "next at " + new Date(t.next_at).toLocaleString() : "on; it starts counting when Aether next looks"))),
    events.length ? el("table", { class: "events" }, events.map((e) => el("tr", {},
      el("td", {}, new Date(e.at).toLocaleString()), el("td", {}, e.timer),
      el("td", {}, (OUTCOMES[e.outcome] || e.outcome) + (e.detail ? ": " + e.detail : "")),
      el("td", {}, e.run_id ? el("a", { href: "#workflows/" + e.run_id }, "Open run") : ""))))
      : el("p", { class: "muted" }, "No timer has come due yet."));
}

// triggerEditor is the part of the builder that says when a workflow starts by
// itself. Starting it by hand always works, so only timers are set up.
export function triggerEditor(ctx) {
  const timers = ctx.draft.triggers;
  return el("div", { class: "card triggers" },
    el("h2", {}, "When it runs"),
    el("p", { class: "muted" }, "You can always start it by hand. A timer starts it by itself, only while Aether is running: " +
      "runs missed while it was off are not made up, and it waits while its last run is still going."),
    timers.map((timer, i) => {
      const enabled = el("input", { type: "checkbox", checked: timer.enabled, "aria-label": "Switched on" });
      enabled.addEventListener("change", () => { timer.enabled = enabled.checked; });
      const kind = el("select", { "aria-label": "How often" },
        el("option", { value: "every" }, "Every so often"), el("option", { value: "cron" }, "At set times"));
      kind.value = timer.kind;
      kind.addEventListener("change", () => { timer.kind = kind.value; ctx.changed(); });
      return el("div", { class: "timer" },
        field("How often", kind),
        timer.kind === "cron"
          ? el("div", { class: "two" },
            field("Minute hour day month weekday, such as 0 9 * * MON-FRI", bound(textBox("0 9 * * MON-FRI"), timer, "cron")),
            field("Time zone, such as Europe/London (this Mac's if empty)", bound(textBox("this Mac's zone"), timer, "zone")))
          : field("Every, such as 30m or 6h", bound(textBox("1h"), timer, "every")),
        field("Input for each run", bound(textBox("scheduled run"), timer, "input")),
        el("label", { class: "inline" }, enabled, "Switched on"),
        button("Remove timer", { class: "quiet danger", onclick: () => { timers.splice(i, 1); ctx.changed(); } }));
    }),
    timers.length < MAX_TIMERS && button("+ Add a timer", { onclick: () => {
      let n = 1;
      while (timers.some((t) => t.id === "timer" + n)) n++;
      timers.push({ id: "timer" + n, type: "timer", kind: "every", every: "1h", cron: "", zone: "", input: "", enabled: false });
      ctx.changed();
    } }));
}
