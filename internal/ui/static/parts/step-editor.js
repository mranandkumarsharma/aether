// The builder's settings for one step, and for the workflow's triggers. The
// steps themselves, and the blocks inside them, are drawn by flow-canvas.js.

import { area, button, el, field, textBox } from "../core/dom.js";
import { api, canBuild, isMember, there } from "../core/api.js";
import { act } from "../core/page.js";
import { modelName, toolWords } from "./words.js";
import { COMPARISONS, freeStepId, isUnary, names_, newStep, references, scopes, toDefinition } from "./workflow-model.js";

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
export function tryPanel(ctx, step) {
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
    const x = await api("POST", there("/v1/workflow-test"), { step: toDefinition(step), sample });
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
    box.dispatchEvent(new Event("input", { bubbles: true }));
  });
  return select;
}

// text is a text field with its picker.
function text(ctx, step, target, key, label, rows) {
  const box = bound(rows ? area(rows, "") : textBox(""), target, key);
  box.setAttribute("aria-label", label);
  return field(label, el("div", { class: "withpicker" }, box, picker(ctx, step, box, target, key)));
}

function conditionEditor(ctx, step) {
  const mode = el("select", { "aria-label": "How many must hold" },
    el("option", { value: "all" }, "All of these hold"), el("option", { value: "any" }, "Any of these holds"));
  mode.value = step.mode;
  mode.addEventListener("change", () => { step.mode = mode.value; });
  const rows = step.rows.map((row, i) => {
    const left = bound(textBox("value"), row, "left");
    left.setAttribute("aria-label", "Value to test");
    const op = el("select", { "aria-label": "Comparison" }, COMPARISONS.map(([value, label]) => el("option", { value }, label)));
    op.value = row.op;
    op.addEventListener("change", () => { row.op = op.value; ctx.changed(); });
    const right = isUnary(row.op) ? null : bound(textBox("value"), row, "right");
    if (right) right.setAttribute("aria-label", "Compared with");
    const ignore = el("input", { type: "checkbox", checked: row.ignore_case, "aria-label": "Ignore case" });
    ignore.addEventListener("change", () => { row.ignore_case = ignore.checked; });
    return el("div", { class: "comparison" },
      el("div", { class: "withpicker" }, left, picker(ctx, step, left, row, "left")), op,
      right && el("div", { class: "withpicker" }, right, picker(ctx, step, right, row, "right")),
      el("div", { class: "row" }, el("label", { class: "inline" }, ignore, "ignore case"),
        button("Remove", { class: "quiet danger", disabled: step.rows.length === 1,
          onclick: () => { step.rows.splice(i, 1); ctx.changed(); } })));
  });
  return el("div", { class: "condition" }, mode, rows,
    step.rows.length < MAX_CONDITIONS && button("+ condition", { class: "quiet", onclick: () => {
      step.rows.push({ left: "", op: "equals", right: "", ignore_case: false });
      ctx.changed();
    } }));
}

// retryFields lets a step that failed without changing anything try again.
function retryFields(step) {
  const tries = bound(el("input", { type: "number", min: 0, max: 5, "aria-label": "Tries again" }), step, "retry_max");
  const pause = bound(el("input", { type: "text", placeholder: "10s", "aria-label": "Pause between tries" }), step, "retry_wait");
  return [el("div", { class: "two" },
    field("Tries again if it fails (0 to 5)", tries),
    field("Pause between tries", pause)),
  el("p", { class: "muted" }, "Only if the failed try changed nothing. Anything that may have changed something is never repeated.")];
}

// stepFields are the settings of one step, as the inspector shows them.
export function stepFields(ctx, step) {
  return [...fieldsFor(ctx, step), ...(["agent", "tool", "classify", "extract"].includes(step.type) ? retryFields(step) : [])];
}

// Labels for the arguments the ready-made steps use.
const ARG_LABELS = {
  title: "Title", due: "Due, such as tomorrow 9:00 (empty: none)", list: "List (empty: the default)", notes: "Notes",
  start: "Starts, such as tomorrow 10:00", end: "Ends (empty: an hour later)", calendar: "Calendar (empty: the first)",
  days: "Days, from today", body: "Text", folder: "Folder (empty: the default)", to: "To, separated by commas",
  subject: "Subject", text: "Text", url: "Web address", app: "App", message: "Message", method: "Method",
  content_type: "Content type", path: "File", content: "Content",
  phone: "Also send to my phone (Telegram): the message leaves the Mac", unread: "Only unread",
};
const LONG = ["body", "text", "message", "notes", "content"];

// argFields edit a tool step's arguments as fields, one for each, when each is
// plain text, a number, or yes/no; otherwise, or when asked, as JSON (null).
function argFields(ctx, step) {
  let args;
  try { args = JSON.parse(step.arguments || "{}"); } catch { return null; }
  if (step.rawArgs || !args || typeof args !== "object" || Array.isArray(args) || !Object.keys(args).length ||
    Object.values(args).some((v) => !["string", "number", "boolean"].includes(typeof v))) return null;
  const save = () => { step.arguments = JSON.stringify(args, null, 2); };
  const rows = Object.keys(args).map((key) => {
    const label = ARG_LABELS[key] || key.replace(/_/g, " ");
    if (typeof args[key] === "boolean") {
      const tick = el("input", { type: "checkbox", checked: args[key], "aria-label": label });
      tick.addEventListener("change", () => { args[key] = tick.checked; save(); });
      return el("label", { class: "inline" }, tick, label);
    }
    const box = LONG.includes(key) ? area(3, "") : el("input", { type: typeof args[key] === "number" ? "number" : "text" });
    box.value = String(args[key]);
    box.setAttribute("aria-label", label);
    box.addEventListener("input", () => {
      args[key] = typeof args[key] === "number" ? Number(box.value) : typeof args[key] === "boolean" ? box.value === "true" : box.value;
      save();
    });
    return field(label, box);
  });
  const asJSON = button("Edit as JSON", { class: "quiet", onclick: () => { step.rawArgs = true; ctx.changed(); } });
  return [...rows, el("p", { class: "muted" }, "Text may use values, such as {{input}} or {{steps.task1.output}}. ", asJSON)];
}

// text_ is a watch's address, which may use values.
const text_ = (ctx, step) => text(ctx, step, step, "input", "Page to watch, an https address (may use values)", 1);

// whoAnswers names the account a question is for. That person answers it in
// their Needs you, seeing only the question; this account can answer too.
// Empty, this account or an admin answers.
function whoAnswers(step) {
  const box = bound(textBox("empty: you, or an admin"), step, "approver");
  box.setAttribute("aria-label", "Who answers");
  box.setAttribute("autocomplete", "off");
  return field("Who answers: an account's name (they see only the question, in their Needs you; you can answer too)", box);
}

// waitField is how long a step waits for a person; empty is for ever.
function waitField(step, after) {
  const box = bound(textBox("for ever"), step, "duration");
  box.setAttribute("aria-label", "Wait at most");
  return field("Wait at most, such as 30m or 2h (empty: for ever; then " + after + ")", box);
}

// codeFields edit a code step's program and input in place of its JSON.
function codeFields(ctx, step) {
  let args = {};
  try { args = JSON.parse(step.arguments || "{}"); } catch { /* starts empty */ }
  const save = () => { step.arguments = JSON.stringify(args); };
  const program = area(10, "print('hello')");
  program.value = args.code || "";
  program.classList.add("code");
  program.setAttribute("aria-label", "Python code");
  program.spellcheck = false;
  program.addEventListener("input", () => { args.code = program.value; save(); });
  const input = area(2, "{{input}}");
  input.value = args.input || "";
  input.setAttribute("aria-label", "Input for the program");
  input.addEventListener("input", () => { args.input = input.value; save(); });
  return [field("Python code", program), field("Input, given on stdin (may use values)", input)];
}

const inside = (what) => el("p", { class: "muted" }, what + " are on the canvas: use the + inside the block to add them.");

function fieldsFor(ctx, step) {
  switch (step.type) {
    case "agent": {
      const choose = el("select", { "aria-label": "Agent" }, el("option", { value: "" }, "Choose an agent…"),
        ctx.agents.map((a) => el("option", { value: a.name }, a.name + "  —  " + modelName(a.model))));
      choose.value = step.agent;
      choose.addEventListener("change", () => { step.agent = choose.value; });
      return [field("Agent", choose), text(ctx, step, step, "input", "Instruction", 4)];
    }
    case "classify":
    case "extract": {
      const choose = el("select", { "aria-label": "Agent" }, el("option", { value: "" }, "Choose an agent…"),
        ctx.agents.map((a) => el("option", { value: a.name }, a.name + "  —  " + modelName(a.model))));
      choose.value = step.agent;
      choose.addEventListener("change", () => { step.agent = choose.value; });
      if (step.type === "classify") {
        const kinds = bound(area(4, "bug\nquestion\nother"), step, "options");
        kinds.setAttribute("aria-label", "Kinds");
        const name = bound(textBox("kind"), step, "name");
        name.setAttribute("aria-label", "Keep the kind as");
        return [field("Agent", choose), text(ctx, step, step, "input", "Text to classify", 3),
          field("Kinds, one per line", kinds), field("Keep the kind as the variable (optional)", name),
          el("p", { class: "muted" }, "The agent answers with one of the kinds; any other answer fails the step. Follow it with a Switch to go a different way for each kind.")];
      }
      const fields = bound(textBox("name, email, date"), step, "fields");
      fields.setAttribute("aria-label", "Fields to take out");
      return [field("Agent", choose), text(ctx, step, step, "input", "Text to read", 3),
        field("Fields to take out, separated by commas", fields),
        el("p", { class: "muted" }, "Each field becomes a variable, such as {{vars." + (names_(step.fields)[0] || "name") + "}}; one the text does not give is empty.")];
    }
    case "tool": {
      const choose = el("select", { "aria-label": "Agent" }, el("option", { value: "" }, "Choose an agent…"),
        ctx.agents.map((a) => el("option", { value: a.name }, a.name)));
      choose.value = step.agent;
      choose.addEventListener("change", () => {
        step.agent = choose.value;
        const now = ctx.agents.find((a) => a.name === step.agent);
        // A step made for one tool (a web request, a notification) keeps it;
        // any other loses a tool the new agent cannot use.
        if (!step.preset && (!now || !now.tools.includes(step.tool))) step.tool = "";
        ctx.changed();
      });
      const owner = ctx.agents.find((a) => a.name === step.agent);
      const tools = owner ? owner.tools : [];
      const pick = el("select", { "aria-label": "Tool", disabled: !tools.length },
        el("option", { value: "" }, tools.length ? "Choose a tool…" : "Choose an agent first"),
        tools.map((t) => el("option", { value: t }, toolWords(t) + " (" + t + ")")));
      pick.value = tools.includes(step.tool) ? step.tool : "";
      pick.addEventListener("change", () => { step.tool = pick.value; ctx.changed(); });
      const missing = step.tool && owner && !tools.includes(step.tool);
      const able = step.tool ? ctx.agents.filter((a) => a.tools.includes(step.tool)).map((a) => a.name) : [];
      return [el("div", { class: "two" }, field("Agent whose permissions it uses", choose), field("Tool", pick)),
        missing && el("p", { class: "card attention" }, owner.name + " cannot use " + step.tool + ". " +
          (able.length ? "Agents that can: " + able.join(", ") + "." : "Give an agent this ability on the Agents page.")),
        ...(step.tool === "run_python" ? codeFields(ctx, step) : argFields(ctx, step) || [text(ctx, step, step, "arguments", "Arguments, a JSON object. Text in quotes may use values", 5)]),
        el("p", { class: "muted" }, step.tool === "run_python"
          ? "The program reads the input on stdin; what it prints is this step's answer. It has no network, changes no file, reads only the folders its agent may read, and stops after 30 seconds."
          : "Runs without a model. Anything that changes something asks you first, as it would for the agent.")];
    }
    case "workflow": {
      const own = ctx.draft.name.trim();
      const choose = el("select", { "aria-label": "Workflow to run" }, el("option", { value: "" }, "Choose a workflow…"),
        ctx.workflows.filter((w) => w.name !== own).map((w) => el("option", { value: w.name }, w.name)));
      choose.value = step.workflow;
      choose.addEventListener("change", () => { step.workflow = choose.value; });
      const returns = bound(textBox("greeting, count"), step, "returns");
      returns.setAttribute("aria-label", "Variables to take back");
      return [field("Workflow", choose), text(ctx, step, step, "input", "Input for it", 3),
        text(ctx, step, step, "with", "Values for its params, one per line as name = value", 2),
        field("Variables to take back, separated by commas", returns),
        el("p", { class: "muted" }, "Runs as a run of its own, which you can open, and waits for it. It uses the newest saved version, and its last answer is this step's answer.")];
    }
    case "parallel": {
      const own = ctx.draft.name.trim();
      const rows = step.branches.map((b, i) => {
        const choose = el("select", { "aria-label": "Workflow for branch " + (i + 1) }, el("option", { value: "" }, "Choose a workflow…"),
          ctx.workflows.filter((w) => w.name !== own).map((w) => el("option", { value: w.name }, w.name)));
        choose.value = b.workflow;
        choose.addEventListener("change", () => { b.workflow = choose.value; ctx.changed(); });
        const input = el("input", { type: "text", "aria-label": "Input for branch " + (i + 1), placeholder: "{{input}}" });
        input.value = b.input;
        input.addEventListener("input", () => { b.input = input.value; });
        return el("div", { class: "caserow" }, el("span", { class: "muted" }, String(i + 1)), choose, input,
          button("Remove", { class: "quiet danger", disabled: step.branches.length <= 2,
            onclick: () => { step.branches.splice(i, 1); ctx.changed(); } }));
      });
      return [field("Workflows to run at once, each with its input", el("div", { class: "cases" }, rows)),
        button("+ Add a branch", { disabled: step.branches.length >= 10,
          onclick: () => { step.branches.push({ workflow: "", input: "{{input}}" }); ctx.changed(); } }),
        el("p", { class: "muted" }, "Each branch is a run of its own, which you can open. This step waits for all of them; their last answers, as a JSON list, are {{steps." + step.id + ".output}}. If one fails, the others are stopped.")];
    }
    case "approval":
      return [text(ctx, step, step, "message", "Question for you", 3), whoAnswers(step), waitField(step, "no decision in time counts as denied"),
        el("p", { class: "muted" }, "Its answer is {{steps." + step.id + ".output}}: approved or denied. " +
          (step.else.length ? "If denied, its If denied steps run and the workflow goes on." : "If denied, the run stops; add steps under If denied on the canvas to go on another way instead."))];
    case "ask": {
      const options = bound(area(4, "yes\nno"), step, "options");
      options.setAttribute("aria-label", "Answers to choose from");
      const name = bound(textBox("answer"), step, "name");
      name.setAttribute("aria-label", "Keep the answer as");
      const fallback = bound(textBox("such as friendly"), step, "value");
      fallback.setAttribute("aria-label", "Answer if no one answers in time");
      return [text(ctx, step, step, "message", "Question", 3), whoAnswers(step),
        field("Answers to choose from, one per line (leave empty to let the person type an answer)", options),
        waitField(step, "with no default answer, the step fails"),
        step.duration.trim() && field("Answer if no one answers in time (empty: the step fails)", fallback),
        field("Keep the answer as the variable", name),
        el("p", { class: "muted" }, "The run waits until someone answers on the run's page. Later steps use the answer as {{vars." + (step.name || "answer") + "}}.")];
    }
    case "pick": case "split": case "join": case "append": {
      const name = bound(textBox("name"), step, "name");
      name.setAttribute("aria-label", "Keep it as");
      const label = { pick: "JSON to pick from, such as {{steps.request1.output}}", split: "Text to split", join: "List to join, such as {{vars.results}}",
        append: "Value to add, such as {{steps.task1.output}}" }[step.type];
      const extra = [];
      if (step.type === "pick") {
        const path = bound(textBox("customer.email"), step, "path");
        path.setAttribute("aria-label", "Path");
        extra.push(field("Path: names and positions joined by dots, such as customer.email or items.0.name", path));
      }
      if (step.type === "split" || step.type === "join") {
        const sep = bound(textBox("one per line"), step, "separator");
        sep.setAttribute("aria-label", "Separator");
        extra.push(field("Separator, such as , or ; (empty: one per line)", sep));
      }
      return [text(ctx, step, step, "value", label, 2), ...extra, field("Keep it as the variable", name),
        el("p", { class: "muted" }, {
          pick: "Later steps use it as {{vars." + (step.name || "name") + "}}. Nothing there fails the step.",
          split: "A list, for a For each over {{vars." + (step.name || "list") + "}} with JSON items.",
          join: "Text, as {{vars." + (step.name || "text") + "}}.",
          append: "Each time this step runs, the value is added to the list {{vars." + (step.name || "results") + "}}. In a loop, it gathers every pass's answer.",
        }[step.type])];
    }
    case "wait_url": {
      const readers = ctx.agents.filter((a) => a.tools.includes("web_fetch"));
      const choose = el("select", { "aria-label": "Agent" }, el("option", { value: "" }, readers.length ? "Choose an agent…" : "No agent may read web pages"),
        readers.map((a) => el("option", { value: a.name }, a.name)));
      choose.value = step.agent;
      choose.addEventListener("change", () => { step.agent = choose.value; ctx.changed(); });
      const every = bound(textBox("15m"), step, "every");
      every.setAttribute("aria-label", "Look every");
      const most = bound(textBox("24h"), step, "duration");
      most.setAttribute("aria-label", "Watch at most");
      const text = bound(textBox("such as In stock"), step, "value");
      text.setAttribute("aria-label", "Wait for this text");
      return [field("Agent whose web permission it uses (the page's site must be one it may read)", choose),
        text_(ctx, step),
        el("div", { class: "two" }, field("Look every (1m to 24h)", every), field("Watch at most (up to 168h)", most)),
        field("Wait for this text on the page (empty: until the page changes)", text),
        el("p", { class: "muted" }, "When the run gets here, you approve the watch once, seeing what it will do; then it looks quietly. The page's text is {{steps." + step.id + ".output}}.")];
    }
    case "wait_file": {
      const path = bound(textBox("/Users/you/Downloads/report.pdf"), step, "path");
      path.setAttribute("aria-label", "File to wait for");
      const limit = bound(textBox("1h"), step, "duration");
      limit.setAttribute("aria-label", "Wait at most");
      return [field("File to wait for, a full path (may use values; ~/ for your home folder)", path),
        field("Wait at most, such as 30m or 2h (from 1m to 168h)", limit),
        el("p", { class: "muted" }, "It looks every few seconds. When the file is there the run goes on, with its path as {{steps." + step.id + ".output}}; if it does not come in time, the step fails.")];
    }
    case "fail":
      return [text(ctx, step, step, "message", "Why it stops", 2)];
    case "set_variable": {
      const kind = el("select", { "aria-label": "Kind of value" },
        ["text", "number", "boolean", "json"].map((k) => el("option", { value: k }, k)));
      kind.value = step.value_type || "text";
      kind.addEventListener("change", () => { step.value_type = kind.value; });
      const name = bound(textBox("status"), step, "name");
      name.setAttribute("aria-label", "Variable name");
      return [el("div", { class: "two" }, field("Name", name), field("Kind of value", kind)),
        text(ctx, step, step, "value", "Value", 2)];
    }
    case "if_else":
      return [field("When", conditionEditor(ctx, step)), inside("The steps for each answer")];
    case "switch": {
      const ignore = el("input", { type: "checkbox", checked: step.ignore_case, "aria-label": "Ignore capitals" });
      ignore.addEventListener("change", () => { step.ignore_case = ignore.checked; });
      const cases = step.cases.map((c, i) => {
        const match = bound(textBox("such as urgent"), c, "match");
        match.setAttribute("aria-label", "Case " + (i + 1) + " matches");
        return el("div", { class: "caserow" }, el("span", { class: "muted" }, String(i + 1)), match,
          button("Remove", { class: "quiet danger", disabled: step.cases.length === 1, title: c.steps.length ? "Its steps are removed too" : "Remove this case",
            onclick: () => { step.cases.splice(i, 1); ctx.changed(); } }));
      });
      return [text(ctx, step, step, "value", "Value to compare, such as an answer", 2),
        el("label", { class: "inline" }, ignore, "Ignore capitals"),
        field("Cases: the first one equal to the value runs (spaces at the ends do not count)", el("div", { class: "cases" }, cases,
          step.cases.length < 20 && button("+ Add a case", { class: "quiet", onclick: () => { step.cases.push({ match: "", steps: [] }); ctx.changed(); } }))),
        inside("The steps for each case, and for Otherwise")];
    }
    case "while": {
      const limit = bound(el("input", { type: "number", min: 1, max: 100, "aria-label": "Most times" }), step, "max_iterations");
      return [field("While", conditionEditor(ctx, step)), field("At most this many times (up to 100)", limit), inside("The steps to repeat")];
    }
    case "for_each": {
      const format = el("select", { "aria-label": "How the list is written" },
        el("option", { value: "lines" }, "One item on each line"), el("option", { value: "json" }, "A JSON list"));
      format.value = step.format || "json";
      format.addEventListener("change", () => { step.format = format.value; });
      const names = (step.as || "item");
      const as = bound(textBox("item"), step, "as");
      as.setAttribute("aria-label", "Each item is called");
      return [text(ctx, step, step, "items", "List", 3), el("div", { class: "two" }, field("The list is written as", format),
        field("Each item is called (and " + names + "_index is its position)", as)), inside("The steps for each item")];
    }
    case "sleep_for": {
      const d = bound(textBox("5m"), step, "duration");
      d.setAttribute("aria-label", "How long");
      return [field("For how long, such as 30m or 2h", d)];
    }
    case "sleep_until":
      return [text(ctx, step, step, "until", "Until, such as 2026-12-25T09:00:00Z")];
    case "together": {
      const rows = step.body.map((l, i) => el("li", {}, el("span", {}, l.id + " · " + l.body.length + (l.body.length === 1 ? " step" : " steps")),
        step.body.length > 2 && button("Remove", { class: "link", "aria-label": "Remove lane " + l.id, onclick: () => { step.body.splice(i, 1); ctx.changed(); } })));
      const add = button("Add a lane", { class: "secondary", onclick: () => {
        step.body.push(newStep("lane", freeStepId([...ctx.draft.steps], "lane")));
        ctx.changed();
      } });
      add.disabled = step.body.length >= 8;
      return [el("p", { class: "muted" }, "Each lane runs its steps one after another, beside the other lanes. The run goes on when every lane is done. If a lane fails, the others start nothing more, and this step fails."),
        el("ol", { class: "lanelist" }, rows), add,
        el("p", { class: "muted" }, "A lane cannot use what the lanes beside it make, nor ask a person; steps after this one can use everything.")];
    }
    default:
      return [el("p", { class: "muted" }, "Ends the run here, as a success.")];
  }
}

// editorContext prepares what the settings need for the draft as it is now.
export function editorContext(draft, agents, kinds, changed, workflows) {
  return { draft, agents, kinds, changed, workflows, scopes: scopes(draft.steps, names_(draft.params)) };
}

const MAX_TRIGGERS = 5;

const OUTCOMES = {
  STARTED: "started a run", SKIPPED: "waited", FAILED: "could not start a run",
  REFUSED: "turned a call away", WATCHING: "",
};

// Secrets made on this page, shown until the page is left: only their hash is kept.
const shownSecrets = new Map();

// triggerState says what a saved trigger is doing.
function triggerState(t) {
  if (!t.enabled) return "switched off";
  if (t.type === "webhook") return t.secret_at ? "on; it takes calls with its secret" : "on, but it needs a secret before it takes calls";
  if (t.type === "folder") return "watching " + t.folder + (t.pattern ? " for " + t.pattern : "") + "; a new file starts a run within seconds";
  if (t.type === "mail") return "watching the inbox; it looks every " + (t.every || "5m") + ", and each new mail starts a run";
  return t.next_at ? "next at " + new Date(t.next_at).toLocaleString() : "on; it starts counting when Aether next looks";
}

// hookBox shows where a saved webhook takes calls, and makes its secret.
function hookBox(workflowId, t) {
  const key = workflowId + "/" + t.id;
  const shown = shownSecrets.get(key);
  const make = act(button(t.secret_at ? "Make a new secret" : "Make a secret", {
    class: t.secret_at ? "quiet" : "primary", disabled: !canBuild(),
    title: canBuild() ? "The old secret stops working" : "Needs an admin session: run aether ui -admin",
  }), async () => {
    shownSecrets.set(key, await api("POST", there("/v1/workflows/" + encodeURIComponent(workflowId) + "/hooks/" + encodeURIComponent(t.id) + "/secret")));
  });
  const box = el("div", { class: "hookbox" },
    el("p", {}, el("strong", {}, t.id), " takes a POST at ", el("code", {}, t.url)),
    el("p", { class: "muted" }, t.secret_at ? "Its secret was made " + new Date(t.secret_at).toLocaleString() + "." : "It has no secret yet."),
    shown && el("div", { class: "secret" },
      el("p", {}, "Copy the secret now: it is not shown again. For example:"),
      el("pre", {}, "curl -X POST '" + shown.url + "' \\\n  -H '" + shown.header + ": " + shown.secret + "' \\\n  --data 'the input for the run'"),
      button("Hide it", { class: "quiet", onclick: () => { shownSecrets.delete(key); box.querySelector(".secret").remove(); } })),
    el("div", { class: "actions" }, make));
  return box;
}

// triggerActivity shows what each saved trigger is doing and what it did:
// timers coming due, webhook calls, and files seen. Everything is text.
export function triggerActivity(workflowId, triggers) {
  const events = triggers.flatMap((t) => t.events.map((e) => ({ ...e, trigger: t.id })))
    .sort((a, b) => new Date(b.at) - new Date(a.at)).slice(0, 20);
  return el("div", { class: "card timeractivity" },
    el("h3", {}, "Trigger activity"),
    triggers.map((t) => el("p", { class: "muted" }, t.id + ": " + triggerState(t))),
    triggers.filter((t) => t.type === "webhook").map((t) => hookBox(workflowId, t)),
    events.length ? el("table", { class: "events" }, events.map((e) => el("tr", {},
      el("td", {}, new Date(e.at).toLocaleString()), el("td", {}, e.trigger),
      el("td", {}, [OUTCOMES[e.outcome] ?? e.outcome, e.detail].filter(Boolean).join(": ")),
      el("td", {}, e.run_id ? el("a", { href: "#workflows/" + e.run_id }, "Open run") : ""))))
      : el("p", { class: "muted" }, "No trigger has done anything yet."));
}

// One trigger's settings.
function triggerCard(ctx, t, remove) {
  const enabled = el("input", { type: "checkbox", checked: t.enabled, "aria-label": "Switched on" });
  enabled.addEventListener("change", () => { t.enabled = enabled.checked; ctx.changed(); });
  const head = el("div", { class: "row" }, el("strong", {}, t.id), el("span", { class: "muted" }, KINDS[t.type]),
    el("span", { class: "grow" }), el("label", { class: "inline" }, enabled, "Switched on"));
  const removal = button("Remove", { class: "quiet danger", "aria-label": "Remove " + t.id, onclick: remove });
  if (t.type === "webhook") {
    return el("div", { class: "tcard webhook" }, head,
      el("p", { class: "muted" }, "A program on this Mac starts a run by sending a POST, with the webhook's secret, to the address shown under Trigger activity once it is saved. " +
        "The body of the request is the run's input. While its last run is still going, a call is refused (429), and the caller may try again."),
      field("Input when a call has no body", bound(textBox("webhook call"), t, "input")),
      removal);
  }
  if (t.type === "after") {
    const which = el("select", { "aria-label": "Workflow it follows" }, el("option", { value: "" }, "Choose a workflow…"),
      ctx.workflows.filter((w) => w.name !== ctx.draft.name.trim()).map((w) => el("option", { value: w.name }, w.name)));
    which.value = t.workflow || "";
    which.addEventListener("change", () => { t.workflow = which.value; ctx.changed(); });
    const on = el("select", { "aria-label": "When it" },
      el("option", { value: "done" }, "is done"), el("option", { value: "failed" }, "fails"), el("option", { value: "ended" }, "ends either way"));
    on.value = t.on || "done";
    on.addEventListener("change", () => { t.on = on.value; ctx.changed(); });
    return el("div", { class: "tcard after" }, head,
      el("p", { class: "muted" }, "When a run of the other workflow ends, this one starts, with that run's last answer as its input. " +
        "Workflows that follow each other stop after a few in a row."),
      el("div", { class: "two" }, field("After the workflow", which), field("When it", on)),
      removal);
  }
  if (t.type === "mail") {
    const from = bound(textBox("ana@example.com"), t, "from");
    from.setAttribute("aria-label", "From");
    const subject = bound(textBox("invoice"), t, "subject");
    subject.setAttribute("aria-label", "Subject has");
    const every = bound(textBox("5m"), t, "every");
    every.setAttribute("aria-label", "Look every");
    return el("div", { class: "tcard mail" }, head,
      el("p", { class: "muted" }, "Each new mail in your Gmail inbox starts a run. Its input is the mail's number, sender, subject and time; a Read an email step gives its text. " +
        "Mail already there when it is switched on is left alone. A mail is from outside: in a run it starts, any step that would send or change something asks you first."),
      el("div", { class: "two" }, field("From has (any sender if empty)", from), field("Subject has (any if empty)", subject)),
      field("Look every, from 1m to 1h (5m if empty)", every),
      removal);
  }
  if (t.type === "folder") {
    const folder = bound(textBox("/Users/you/Downloads"), t, "folder");
    folder.setAttribute("aria-label", "Folder to watch");
    const pattern = bound(textBox("*.pdf"), t, "pattern");
    pattern.setAttribute("aria-label", "Only names like");
    return el("div", { class: "tcard folder" }, head,
      el("p", { class: "muted" }, "Each new file in the folder starts a run, with its full path as the input. Files already there when it is switched on are left alone; " +
        "files that arrive while Aether is off are picked up when it starts. macOS may ask to let Aether see folders such as Downloads." +
        (isMember() ? " It must be a folder an admin allowed you." : "")),
      field("Folder to watch, a full path", folder),
      field("Only names like, such as *.pdf (every file if empty; capitals ignored)", pattern),
      removal);
  }
  const kind = el("select", { "aria-label": "How often" },
    el("option", { value: "every" }, "Every so often"), el("option", { value: "cron" }, "At set times"));
  kind.value = t.kind;
  kind.addEventListener("change", () => { t.kind = kind.value; ctx.changed(); });
  return el("div", { class: "tcard timer" }, head,
    field("How often", kind),
    t.kind === "cron"
      ? el("div", { class: "two" },
        field("Minute hour day month weekday", bound(textBox("0 9 * * MON-FRI"), t, "cron")),
        field("Time zone (this Mac's if empty)", bound(textBox("this Mac's zone"), t, "zone")))
      : field("Every, such as 30m or 6h", bound(textBox("1h"), t, "every")),
    field("Input for each run", bound(textBox("scheduled run"), t, "input")),
    field("If Aether was not running at a time", missedPicker(ctx, t)),
    removal);
}

// missedPicker says what a timer does about a time it missed.
function missedPicker(ctx, t) {
  const pick = el("select", { "aria-label": "If a time is missed" },
    el("option", { value: "" }, "Run once as soon as it can"), el("option", { value: "skip" }, "Skip it; wait for the next time"));
  pick.value = t.missed || "";
  pick.addEventListener("change", () => { t.missed = pick.value; ctx.changed(); });
  return pick;
}

const KINDS = { timer: "Timer", webhook: "Webhook", folder: "Folder watch", after: "After another workflow", mail: "New mail" };

// newTrigger is a trigger as the builder edits it, switched off.
export const newTrigger = (type, id) => ({ id, type, kind: "every", every: type === "timer" ? "1h" : "", cron: "", zone: "",
  input: "", folder: "", pattern: "", workflow: "", on: "done", missed: "", from: "", subject: "", enabled: false });

// triggerEditor is the part of the builder that says when a workflow starts by
// itself. Starting it by hand always works, so only triggers are set up.
export function triggerEditor(ctx) {
  const triggers = ctx.draft.triggers;
  const add = (type, prefix) => () => {
    let n = 1;
    while (triggers.some((t) => t.id === prefix + n)) n++;
    triggers.push(newTrigger(type, prefix + n));
    ctx.changed();
  };
  return el("div", { class: "triggers" },
    el("p", { class: "muted" }, "You can always start it by hand: from this page, the command line, or the API. Triggers start it by themselves, only while Aether is running " +
      "and only once switched on. Times a timer missed while Aether was off give one run when it can, or none if set to skip them; it waits while its last run is still going."),
    triggers.map((t, i) => triggerCard(ctx, t, () => { triggers.splice(i, 1); ctx.changed(); })),
    triggers.length < MAX_TRIGGERS && el("div", { class: "actions addtriggers" },
      button("+ Add a timer", { onclick: add("timer", "timer") }),
      button("+ Add a webhook", { onclick: add("webhook", "hook") }),
      button("+ Add a folder watch", { onclick: add("folder", "folder") }),
      !isMember() && button("+ Add a mail watch", { onclick: add("mail", "mail") }),
      button("+ After another workflow", { onclick: add("after", "after") })));
}
