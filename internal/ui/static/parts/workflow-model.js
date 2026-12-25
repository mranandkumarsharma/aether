// Workflow steps as the builder edits them, and as the daemon stores them.
// While editing, every step carries every field, so that changing its type or
// opening a block never loses what was typed; only the fields its type uses
// are sent.

export const FIELDS = {
  agent: ["agent", "input", "retry", "undo"],
  tool: ["agent", "tool", "arguments", "retry", "undo"],
  classify: ["agent", "input", "options", "name", "retry"],
  extract: ["agent", "input", "fields", "retry"],
  parallel: ["branches"],
  workflow: ["workflow", "input", "with", "returns", "undo"],
  approval: ["message", "else", "duration", "approver"],
  ask: ["message", "options", "name", "duration", "value", "approver"],
  set_variable: ["name", "value", "value_type"],
  pick: ["name", "value", "path"],
  split: ["name", "value", "separator"],
  join: ["name", "value", "separator"],
  append: ["name", "value"],
  wait_file: ["path", "duration"],
  wait_url: ["agent", "input", "every", "duration", "value"],
  if_else: ["condition", "then", "else"],
  switch: ["value", "cases", "else", "ignore_case"],
  for_each: ["items", "format", "as", "max_items", "body"],
  while: ["condition", "max_iterations", "body"],
  together: ["body"],
  lane: ["body"],
  fail: ["message"],
  stop: [],
  break: [],
  continue: [],
  sleep_for: ["duration"],
  sleep_until: ["until"],
};

export const COMPARISONS = [
  ["equals", "is"], ["not_equals", "is not"], ["contains", "contains"], ["not_contains", "does not contain"],
  ["starts_with", "starts with"], ["ends_with", "ends with"], ["greater_than", "is greater than"],
  ["less_than", "is less than"], ["is_empty", "is empty"], ["is_not_empty", "is not empty"],
];
export const isUnary = (op) => op === "is_empty" || op === "is_not_empty";

const WORDS = {
  agent: "task", tool: "tool", classify: "classify", extract: "extract", parallel: "parallel", workflow: "subflow", approval: "approval", ask: "ask", set_variable: "variable", if_else: "if", switch: "switch", for_each: "each",
  while: "while", fail: "fail", stop: "stop", sleep_for: "wait", sleep_until: "until",
  pick: "pick", split: "split", join: "join", append: "add", wait_file: "file", break: "leave", continue: "next", wait_url: "watch", together: "together", lane: "lane",
};

const blankRow = () => ({ left: "", op: "equals", right: "", ignore_case: false });

// Every step being edited has a uid, which is never saved: names can change,
// and the builder still needs to know which step is which.
let uids = 0;
export const nextUid = () => "u" + ++uids;

export const BLOCKS = ["then", "else", "body", "on_error", "undo"];

export function newStep(type, id) {
  const step = {
    uid: nextUid(), id, type, agent: "", workflow: "", with: "", returns: "", input: "", tool: "", arguments: "{}", message: "", name: "", value: "", value_type: "text",
    mode: "all", rows: [blankRow()], then: [], else: [], items: "", format: "lines", as: "", max_items: 50,
    body: [], max_iterations: 10, duration: type === "sleep_for" ? "5m" : "", until: "", on_error: [], handler: false, undo: [], undoing: false,
    cases: type === "switch" ? [{ match: "", steps: [] }, { match: "", steps: [] }] : [], ignore_case: false,
    options: type === "classify" ? "bug\nquestion\nother" : "", fields: type === "extract" ? "name, email" : "",
    branches: type === "parallel" ? [{ workflow: "", input: "{{input}}" }, { workflow: "", input: "{{input}}" }] : [],
    path: type === "pick" ? "customer.email" : "", separator: "", every: type === "wait_url" ? "15m" : "", approver: "",
    retry_max: 0, retry_wait: "",
  };
  if (["pick", "split", "join", "append"].includes(type)) step.name = { pick: "picked", split: "list", join: "text", append: "results" }[type];
  if (type === "wait_file") step.duration = "1h";
  if (type === "wait_url") { step.duration = "24h"; step.input = "https://"; }
  if (type === "ask") step.name = "answer";
  if (type === "classify") step.name = "kind";
  return step;
}

// innerLists are the lists of steps inside a step, a switch's cases included.
export const innerLists = (s) => [s.then, s.else, s.body, s.on_error, s.undo || [], ...(s.cases || []).map((c) => c.steps)];

// every step in a list, and in the blocks inside it
export function* allSteps(steps) {
  for (const s of steps) {
    yield s;
    for (const inner of innerLists(s)) yield* allSteps(inner);
  }
}

// A name for a new step that no other step has.
export function freeStepId(root, type) {
  const taken = new Set([...allSteps(root)].map((s) => s.id));
  for (let n = 1; ; n++) {
    if (!taken.has(WORDS[type] + n)) return WORDS[type] + n;
  }
}

// The step as the builder edits it, from the step as the daemon stores it.
export function fromDefinition(s) {
  // A new step starts filled in; one that was saved without a setting keeps
  // it empty, which is the daemon's own default.
  const step = { ...newStep(s.type, s.id), name: "", duration: "", every: "", value_type: "", format: "", max_items: "" };
  for (const field of ["agent", "workflow", "input", "message", "name", "value", "items", "as", "duration", "until", "path", "separator", "every", "approver"]) {
    if (s[field] != null) step[field] = s[field];
  }
  if (s.with) step.with = Object.entries(s.with).map(([k, v]) => k + " = " + v).join("\n");
  if (s.returns) step.returns = s.returns.join(", ");
  if (s.tool) step.tool = s.tool;
  if (s.arguments) step.arguments = JSON.stringify(s.arguments, null, 2);
  if (s.value_type) step.value_type = s.value_type;
  if (s.format) step.format = s.format;
  if (s.max_items) step.max_items = s.max_items;
  if (s.max_iterations) step.max_iterations = s.max_iterations;
  if (s.retry) {
    step.retry_max = s.retry.max;
    step.retry_wait = s.retry.wait || "";
  }
  if (s.cases) step.cases = s.cases.map((c) => ({ match: c.match || "", steps: (c.steps || []).map(fromDefinition) }));
  if (s.ignore_case) step.ignore_case = true;
  if (s.options) step.options = s.options.join("\n");
  if (s.fields) step.fields = s.fields.join(", ");
  if (s.branches) step.branches = s.branches.map((b) => ({ workflow: b.workflow || "", input: b.input || "" }));
  if (s.condition) {
    step.mode = s.condition.any && s.condition.any.length ? "any" : "all";
    step.rows = (s.condition[step.mode] || []).map((c) => ({ ...blankRow(), ...c }));
  }
  for (const block of ["then", "else", "body", "on_error", "undo"]) step[block] = (s[block] || []).map(fromDefinition);
  step.handler = step.on_error.length > 0;
  step.undoing = step.undo.length > 0;
  return step;
}

// The step as the daemon stores it: only what its type uses.
export function toDefinition(step) {
  const out = { id: step.id, type: step.type };
  for (const field of FIELDS[step.type]) {
    if (field === "condition") {
      out.condition = {
        [step.mode]: step.rows.map((r) => {
          const row = { left: r.left, op: r.op };
          if (!isUnary(r.op) && r.right !== "") row.right = r.right;
          if (r.ignore_case) row.ignore_case = true;
          return row;
        }),
      };
    } else if (field === "arguments") {
      let args;
      try {
        args = JSON.parse(step.arguments || "{}");
      } catch (error) {
        throw new Error("The arguments of " + step.id + " are not valid JSON: " + error.message);
      }
      if (args === null || typeof args !== "object" || Array.isArray(args)) {
        throw new Error("The arguments of " + step.id + " must be a JSON object, such as {\"path\": \"notes/a.md\"}");
      }
      if (Object.keys(args).length) out.arguments = args;
    } else if (field === "with") {
      const given = {};
      for (const line of step.with.split("\n").filter((l) => l.trim())) {
        const at = line.indexOf("=");
        if (at < 1 || !line.slice(0, at).trim()) {
          throw new Error("In " + step.id + ", write each value as name = value, on its own line.");
        }
        given[line.slice(0, at).trim()] = line.slice(at + 1).trim();
      }
      if (Object.keys(given).length) out.with = given;
    } else if (field === "cases") {
      out.cases = step.cases.map((c) => (c.steps.length ? { match: c.match, steps: c.steps.map(toDefinition) } : { match: c.match }));
    } else if (field === "options") {
      const options = step.options.split("\n").map((o) => o.trim()).filter(Boolean);
      if (options.length) out.options = options;
    } else if (field === "ignore_case") {
      if (step.ignore_case) out.ignore_case = true;
    } else if (field === "returns") {
      const names = names_(step.returns);
      if (names.length) out.returns = names;
    } else if (field === "branches") {
      out.branches = step.branches.map((b) => ({ workflow: b.workflow, input: b.input }));
    } else if (field === "fields") {
      const names = names_(step.fields);
      if (names.length) out.fields = names;
    } else if (field === "retry") {
      if (Number(step.retry_max) > 0) {
        out.retry = { max: Number(step.retry_max) };
        if (step.retry_wait.trim()) out.retry.wait = step.retry_wait.trim();
      }
    } else if (field === "undo") {
      if (step.undoing && step.undo.length) out.undo = step.undo.map(toDefinition);
    } else if (["then", "else", "body"].includes(field)) {
      if (step[field].length) out[field] = step[field].map(toDefinition);
    } else if (field === "max_items" || field === "max_iterations") {
      if (Number(step[field]) > 0) out[field] = Number(step[field]);
    } else if (step[field] !== "") {
      out[field] = step[field];
    }
  }
  if (step.handler && step.on_error.length) out.on_error = step.on_error.map(toDefinition);
  return out;
}

// locate finds a step by uid: the list holding it, and where.
export function locate(steps, uid) {
  for (let i = 0; i < steps.length; i++) {
    const s = steps[i];
    if (s.uid === uid) return { list: steps, index: i, step: s };
    for (const inner of innerLists(s)) {
      const found = locate(inner, uid);
      if (found) return found;
    }
  }
  return null;
}

// holds says whether a list is the given step's own block, or inside one.
export function holds(step, list) {
  for (const inner of innerLists(step)) {
    if (inner === list) return true;
    if (inner.some((s) => holds(s, list))) return true;
  }
  return false;
}

// copyStep is a step and everything inside it, with new uids and free names.
export function copyStep(root, step) {
  const copy = JSON.parse(JSON.stringify(step, (k, v) => (TRANSIENT.has(k) ? undefined : v)));
  const taken = new Set([...allSteps(root)].map((s) => s.id));
  const names = new Map();
  const rename = (s) => {
    s.uid = nextUid();
    const base = s.id.replace(/\d+$/, "") || s.type;
    let n = 1;
    while (taken.has(base + n)) n++;
    names.set(s.id, base + n);
    s.id = base + n;
    taken.add(s.id);
    for (const block of BLOCKS) (s[block] ||= []).forEach(rename);
    for (const c of s.cases || []) c.steps.forEach(rename);
  };
  rename(copy);
  // Steps inside the copy use each other's answers, not those of the first.
  renameReferences([copy], names);
  return copy;
}

// What undo keeps: everything a person edits, nothing the page uses for itself.
const TRANSIENT = new Set(["trying", "trial", "sample"]);
export const snapshot = (draft) => JSON.stringify(
  { name: draft.name, params: draft.params, minutes: draft.minutes, tokens: draft.tokens, oneAtATime: draft.oneAtATime, steps: draft.steps, triggers: draft.triggers },
  (k, v) => (TRANSIENT.has(k) ? undefined : v));
export const restoreSnapshot = (draft, text) => Object.assign(draft, JSON.parse(text));

// problem is the first thing a step needs before it can run, or "".
export function problem(step) {
  switch (step.type) {
    case "together": return step.body.length < 2 ? "Give it at least two lanes"
      : step.body.some((l) => !l.body.length) ? "Every lane needs a step" : "";
    case "agent": return !step.agent ? "Choose an agent" : !step.input.trim() ? "Write an instruction" : "";
    case "tool": return !step.agent ? "Choose an agent" : !step.tool ? "Choose a tool" : "";
    case "classify": return !step.agent ? "Choose an agent" : !step.input.trim() ? "Say what to classify"
      : step.options.split("\n").filter((o) => o.trim()).length < 2 ? "List at least two kinds" : "";
    case "parallel": return step.branches.length < 2 ? "Add at least two branches"
      : step.branches.some((b) => !b.workflow) ? "Choose a workflow for each branch" : step.branches.some((b) => !b.input.trim()) ? "Give each branch an input" : "";
    case "extract": return !step.agent ? "Choose an agent" : !step.input.trim() ? "Say what to read" : !names_(step.fields).length ? "Name the fields" : "";
    case "workflow": return step.workflow ? "" : "Choose a workflow";
    case "set_variable": return step.name.trim() ? "" : "Name the variable";
    case "pick": return !step.value.trim() ? "Say which JSON" : !step.path.trim() ? "Say what to pick" : !step.name.trim() ? "Name the variable" : "";
    case "split": case "join": case "append": return !step.value.trim() ? "Say which value" : !step.name.trim() ? "Name the variable" : "";
    case "wait_file": return step.path.trim() ? "" : "Say which file";
    case "wait_url": return !step.agent ? "Choose an agent that may read web pages" : !/^https:\/\/./.test(step.input.trim()) ? "Give the page's https address" : "";
    case "if_else":
    case "while": return step.rows.some((r) => !r.left.trim()) ? "Complete the condition" : "";
    case "switch": return !step.value.trim() ? "Say which value to compare" : step.cases.some((c) => !c.match.trim()) ? "Fill in every case" : "";
    case "for_each": return step.items.trim() ? "" : "Say which list";
    case "approval": return step.message.trim() ? "" : "Write the question";
    case "ask": return !step.message.trim() ? "Write the question" : !step.name.trim() ? "Name the answer" : "";
    case "sleep_for": return step.duration.trim() ? "" : "Say how long";
    case "sleep_until": return step.until.trim() ? "" : "Say until when";
    default: return "";
  }
}

// names_ reads names separated by commas or spaces.
export const names_ = (text) => String(text || "").split(/[\s,]+/).filter(Boolean);

const loopNames = (step) => {
  const as = step.as || "item";
  return [as, as + "_index"];
};

// What each step may refer to, reading the steps in the order they run. This
// follows the daemon's own check, which has the last word.
export function scopes(root, params = []) {
  const found = new Map();
  const outputs = [], variables = [...params];
  const visit = (steps, locals) => {
    for (const s of steps) {
      found.set(s, { outputs: [...outputs], variables: [...variables], locals: [...locals] });
      const loop = s.type === "for_each" ? loopNames(s) : [];
      visit(s.then, locals);
      visit(s.else, locals);
      visit(s.body, [...locals, ...loop]);
      for (const c of s.cases || []) visit(c.steps, locals);
      if (["agent", "tool", "workflow", "classify", "extract", "parallel", "wait_file", "approval", "wait_url"].includes(s.type)) outputs.push(s.id);
      if (["set_variable", "ask", "classify", "pick", "split", "join", "append"].includes(s.type) && s.name && !variables.includes(s.name)) variables.push(s.name);
      if (s.type === "extract") for (const f of names_(s.fields)) if (!variables.includes(f)) variables.push(f);
      if (s.type === "workflow") {
        for (const name of names_(s.returns)) if (!variables.includes(name)) variables.push(name);
      }
      visit(s.on_error, [...locals, "error", "error_step", ...loop]);
      visit(s.undo || [], locals);
    }
  };
  visit(root, []);
  return found;
}

// The values a step's text may use, as [label, placeholder].
export function references(scope) {
  if (!scope) return [];
  return [
    ["workflow input", "{{input}}"],
    ["the date and time now", "{{now}}"],
    ...scope.outputs.map((id) => ["answer of " + id, "{{steps." + id + ".output}}"]),
    ...[...scope.locals, ...scope.variables].map((name) => ["variable " + name, "{{vars." + name + "}}"]),
  ];
}

// When steps are renamed, those that used their answers keep using them. names
// gives the new name of each old one.
export function renameReferences(root, names) {
  const swap = (text) => (typeof text === "string"
    ? text.replace(/\{\{\s*steps\.([A-Za-z0-9_-]+)\.output\s*\}\}/g, (all, id) => (names.has(id) ? "{{steps." + names.get(id) + ".output}}" : all)) : text);
  for (const s of allSteps(root)) {
    for (const field of ["input", "message", "value", "items", "until", "with", "arguments", "path"]) s[field] = swap(s[field]);
    for (const b of s.branches) b.input = swap(b.input);
    for (const row of s.rows) {
      row.left = swap(row.left);
      row.right = swap(row.right);
    }
  }
}

// describeTrigger says in a few words what starts a run, for a saved trigger
// or one being edited.
export function describeTrigger(t) {
  if (t.type === "webhook") return "a webhook call";
  if (t.type === "after") return "after " + (t.workflow || "…") + ({ failed: " fails", ended: " ends" }[t.on] || " is done");
  if (t.type === "mail") return "new mail" + (t.from ? " from " + t.from : "") + (t.subject ? " about " + t.subject : "");
  if (t.type === "folder") return "new files in " + ((t.folder || "").split("/").filter(Boolean).pop() || "…") + (t.pattern ? " (" + t.pattern + ")" : "");
  const cron = t.kind ? t.kind === "cron" : !!t.cron;
  return cron ? "at " + (t.cron || "…") : "every " + (t.every || "…");
}
