"use strict";
// Everything from the daemon may contain text written by a model or a tool.
// It is only ever inserted as text: this file must never parse it as HTML.

const list = document.getElementById("list");
const detail = document.getElementById("detail");
const statusLine = document.getElementById("status");
const KEY = "aether-session";

// Characters that are invisible or reorder text are shown as escapes, so that
// nothing on screen can read differently from what it is.
const deceptive = /[\p{Cf}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}]|[\u0000-\u0008\u000B-\u001F\u007F-\u009F]/gu;
const reveal = (value) => String(value).replace(deceptive, (c) => "\\u{" + c.codePointAt(0).toString(16).toUpperCase() + "}");

function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attrs || {})) {
    if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
    else if (value !== false && value != null) node.setAttribute(name, value === true ? "" : value);
  }
  for (const child of children.flat()) {
    if (child != null && child !== false) node.append(child instanceof Node ? child : reveal(child));
  }
  return node;
}

async function api(method, path, body) {
  const headers = { Authorization: "Aether-Session " + sessionStorage.getItem(KEY) };
  if (body) headers["Content-Type"] = "application/json";
  const res = await fetch(path, { method, headers, body: body && JSON.stringify(body) });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401) throw new Error("Signed out. Run `aether ui` again.");
  if (!res.ok) throw new Error(data.error ? data.error.message : "Request failed: " + res.status);
  return data;
}

async function signIn() {
  const match = location.hash.match(/^#code=([0-9a-f]+)$/);
  if (!match) return;
  // The code works once; remove it from the address and history.
  history.replaceState(null, "", "#runs");
  const res = await fetch("/v1/ui/sessions", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ code: match[1] }),
  });
  if (res.ok) {
    const { session, admin } = await res.json();
    sessionStorage.setItem(KEY, session);
    sessionStorage.setItem(KEY + "-admin", admin ? "1" : "");
  }
}

function route() {
  const [view, id] = location.hash.slice(1).split("/");
  return { view: view || "runs", id: id || "" };
}

const badge = (state) => el("span", { class: "badge " + state }, state.replaceAll("_", " "));
const time = (value) => new Date(value).toLocaleString();

// shown remembers what each pane holds, so unchanged data is not redrawn and
// buttons are not replaced under the pointer.
const shown = new Map();
function draw(pane, data, build) {
  const signature = JSON.stringify([route(), data]);
  if (shown.get(pane) === signature) return;
  shown.set(pane, signature);
  pane.replaceChildren(...[build()].flat().filter(Boolean));
}

const ARM_MS = 800;

// decision is act for a button that answers a question. It works only after it
// has been on screen briefly, so that a second click cannot answer the next
// question unread.
const decision = (button, work) => act(button, work, ARM_MS);

function act(button, work, armMs = 0) {
  const shownAt = Date.now();
  button.addEventListener("click", async (event) => {
    if (event.detail > 1 || Date.now() - shownAt < armMs) return;
    button.disabled = true;
    try {
      await work();
      statusLine.textContent = "";
    } catch (error) {
      statusLine.textContent = error.message;
      button.disabled = false;
    }
    refresh();
  });
  return button;
}

function changeView(text) {
  const marked = /^(Create new file|Replace file)/.test(text);
  return el("pre", {}, text.split("\n").map((line, i) => {
    const kind = marked && i > 0 ? (line[0] === "+" ? "add" : line[0] === "-" ? "del" : "") : "";
    return el("div", { class: kind }, line || " ");
  }));
}

const agentNames = new Map();
const modelOf = new Map();
const isTest = (model) => String(model).startsWith("fake:");

async function agents() {
  const { agents } = await api("GET", "/v1/agents");
  for (const a of agents) {
    agentNames.set(a.id, a.name);
    modelOf.set(a.id, a.model);
  }
  return agents.filter((a) => !isTest(a.model));
}

// realRuns leaves out runs of test models, including those of removed agents.
async function realRuns(executions) {
  for (const x of executions) {
    if (!modelOf.has(x.agent_id)) {
      const a = await api("GET", "/v1/agents/" + encodeURIComponent(x.agent_id));
      agentNames.set(a.id, a.name);
      modelOf.set(a.id, a.model);
    }
  }
  return executions.filter((x) => !isTest(modelOf.get(x.agent_id)));
}

// The new-run form is built once, so typing is never interrupted.
let form;
function runForm(all) {
  if (!form) {
    const select = el("select", { name: "agent" });
    const input = el("textarea", { rows: "3", placeholder: "What should the agent do?" });
    const start = el("button", { class: "primary", type: "button" }, "Start run");
    act(start, async () => {
      if (!input.value.trim()) throw new Error("Enter a message first.");
      const run = await api("POST", "/v1/agents/" + encodeURIComponent(select.value) + "/executions", { input: input.value });
      input.value = "";
      start.disabled = false;
      location.hash = "runs/" + run.id;
    });
    form = { node: el("form", {}, select, input, start), select, signature: "" };
    form.node.addEventListener("submit", (event) => event.preventDefault());
  }
  const signature = all.map((a) => a.id).join();
  if (form.signature !== signature) {
    form.signature = signature;
    form.select.replaceChildren(...all.map((a) => el("option", { value: a.id }, a.name + "  (" + a.model + ")")));
  }
  if (justSaved && all.some((a) => a.id === justSaved)) {
    form.select.value = justSaved;
    justSaved = "";
  }
  return form.node;
}

async function showRuns(id) {
  const all = await agents();
  const executions = await realRuns((await api("GET", "/v1/executions")).executions);
  if (!form || !list.contains(form.node) || form.signature !== all.map((a) => a.id).join()) shown.delete(list);
  draw(list, executions.map((x) => [x.id, x.state]), () => [
    runForm(all),
    ...executions.map((x) =>
      el("a", { class: "item" + (x.id === id ? " on" : ""), href: "#runs/" + x.id },
        el("div", {}, x.input),
        badge(x.state), " ", el("span", { class: "muted" }, time(x.created_at)))),
  ]);
  if (!id) return draw(detail, "none", () => el("p", { class: "muted" }, "Choose a run, or start one."));
  await showRun(id);
}

async function allEvents(path) {
  const events = [];
  for (let after = 0; ; ) {
    const page = (await api("GET", path + "/events?after=" + after)).events;
    if (!page.length) return events;
    events.push(...page);
    after = page[page.length - 1].sequence;
  }
}

async function showRun(id) {
  const path = "/v1/executions/" + encodeURIComponent(id);
  const [run, calls, approvals, events] = await Promise.all([
    api("GET", path),
    api("GET", path + "/tool-invocations").then((r) => r.tool_invocations),
    api("GET", path + "/approvals").then((r) => r.approvals),
    allEvents(path),
  ]);
  draw(detail, [run, calls, approvals, events.length], () => {
    const finished = ["COMPLETED", "FAILED", "CANCELLED"].includes(run.state);
    const cancel = !finished && act(el("button", {}, "Cancel run"), () => api("POST", path + "/cancel"));
    return [
      el("h2", {}, agentNames.get(run.agent_id) || "Run", " ", badge(run.state)),
      el("div", { class: "muted" }, run.id, " · ", time(run.created_at)),
      cancel && el("p", {}, cancel),
      el("h3", {}, "Input"), el("pre", {}, run.input),
      ...approvals.filter((a) => a.state === "PENDING").map((a) => {
        const decide = (decision) => () => api("POST", "/v1/approvals/" + encodeURIComponent(a.id) + "/decision", { decision });
        return el("div", { class: "card" },
          el("h2", {}, a.tool_name + " wants approval"),
          changeView(a.summary),
          decision(el("button", { class: "primary" }, "Approve"), decide("approve")),
          decision(el("button", {}, "Deny"), decide("deny")));
      }),
      ...calls.filter((c) => c.state === "UNKNOWN").map((c) => {
        const resolve = (outcome) => () => api("POST", "/v1/tool-invocations/" + encodeURIComponent(c.id) + "/reconcile", { outcome });
        return el("div", { class: "card" },
          el("h2", {}, "Did " + c.name + " happen?"),
          el("p", {}, c.error || "The outcome is unknown. Check before answering."),
          c.observation && el("p", {}, c.observation),
          el("pre", {}, c.arguments),
          decision(el("button", {}, "It happened"), resolve("succeeded")),
          decision(el("button", {}, "It did not"), resolve("failed")));
      }),
      run.output && el("div", {}, el("h3", {}, "Answer"), el("pre", {}, run.output)),
      run.error && el("div", {}, el("h3", {}, "Error"), el("pre", {}, run.error)),
      calls.length && el("h3", {}, "Tool calls"),
      ...calls.map((c) => el("div", {},
        el("div", {}, badge(c.state), " ", el("strong", {}, c.name), " ", el("span", { class: "muted" }, c.arguments)),
        (c.output || c.error) && el("pre", {}, (c.output || c.error).slice(0, 2000)))),
      el("h3", {}, "Timeline"),
      el("table", {}, events.map((e) => el("tr", {},
        el("td", {}, e.sequence), el("td", {}, new Date(e.created_at).toLocaleTimeString()), el("td", {}, e.type)))),
    ];
  });
}

async function showAgents(id) {
  const all = await agents();
  draw(list, all.map((a) => a.id), () => all.map((a) =>
    el("a", { class: "item" + (a.id === id ? " on" : ""), href: "#agents/" + a.id },
      el("div", {}, a.name), el("span", { class: "muted" }, a.model + " · version " + a.version))));
  const agent = all.find((a) => a.id === id);
  if (!agent) return draw(detail, "none", () => el("p", { class: "muted" }, "Choose an agent to see what it may do."));
  const memories = (await api("GET", "/v1/agents/" + encodeURIComponent(id) + "/memories")).memories;
  draw(detail, [agent, memories], () => {
    const grant = (title, values) => values && values.length ? [el("h3", {}, title), el("pre", {}, values.join("\n"))] : [];
    return [
      el("h2", {}, agent.name),
      el("div", { class: "muted" }, agent.model + " · " + agent.id),
      ...grant("Instructions", agent.instructions ? [agent.instructions] : []),
      ...grant("Tools", agent.tools),
      ...grant("May read", agent.allowed_paths),
      ...grant("May write, with approval", agent.write_paths),
      ...grant("Web sites", agent.allowed_hosts),
      ...grant("Commands", (agent.commands || []).map((c) => c.name + ": " + c.argv.join(" "))),
      ...grant("Memory", memories.map((m) => m.text)),
      isAdmin() && el("p", {}, act(el("button", {}, "Remove agent"), async () => {
        if (!window.confirm("Remove the agent " + agent.name + "? Its memory is deleted; past runs are kept.")) return;
        await api("DELETE", "/v1/agents/" + encodeURIComponent(agent.id));
        location.hash = "agents";
      })),
    ];
  });
}

// ---- Workflows: a builder for the steps, and a view of each run.

const isAdmin = () => !!sessionStorage.getItem(KEY + "-admin");
const stepTitle = { agent: "Agent step", approval: "Approval step" };

// draft is the workflow being edited. It lives here, not in the page, so that
// redrawing never loses what you typed.
let draft = null;

function newDraft(key, definition) {
  const steps = (definition ? definition.steps : [{ id: "task1", type: "agent", agent: "", input: "{{input}}" }])
    .map((step) => ({ agent: "", input: "", message: "", ...step }));
  return { key, id: definition ? definition.id : "", name: definition ? definition.name : "", steps, version: 0, dirty: false };
}

function changed(redraw) {
  draft.dirty = true;
  if (redraw) {
    draft.version++;
    refresh();
  }
}

// A new step is named for what it does, so names still read well after moving.
function freeStepId(type) {
  const word = type === "agent" ? "task" : "approval";
  for (let n = 1; ; n++) {
    if (!draft.steps.some((s) => s.id === word + n)) return word + n;
  }
}

// bound is a text box that writes straight into a step.
function bound(tag, attrs, target, key) {
  const node = el(tag, { ...attrs, oninput: () => { target[key] = node.value; draft.dirty = true; } });
  node.value = target[key];
  return node;
}

// inserts offers the values a step may use: the input, and earlier answers.
function inserts(box, target, key, index) {
  const values = [["the workflow input", "{{input}}"], ...draft.steps.slice(0, index)
    .filter((s) => s.type === "agent")
    .map((s) => ["answer of " + s.id, "{{steps." + s.id + ".output}}"])];
  return el("div", { class: "inserts" }, el("span", { class: "muted" }, "Insert: "), values.map(([label, value]) =>
    el("button", {
      type: "button", class: "chip", onclick: () => {
        box.setRangeText(value, box.selectionStart, box.selectionEnd, "end");
        target[key] = box.value;
        draft.dirty = true;
        box.focus();
      },
    }, label)));
}

function move(index, by) {
  const [step] = draft.steps.splice(index, 1);
  draft.steps.splice(index + by, 0, step);
  changed(true);
}

function stepCard(step, index, agentList) {
  const name = el("input", { type: "text", class: "stepname", "aria-label": "Step name" });
  name.value = step.id;
  name.addEventListener("change", () => {
    const from = "{{steps." + step.id + ".output}}";
    const next = name.value.trim();
    // Later steps that used this one keep pointing at it.
    for (const s of draft.steps) {
      for (const key of ["input", "message"]) s[key] = s[key].split(from).join("{{steps." + next + ".output}}");
    }
    step.id = next;
    changed(true);
  });

  const key = step.type === "agent" ? "input" : "message";
  const box = bound("textarea", {
    rows: "3",
    placeholder: step.type === "agent" ? "What should this agent do?" : "What should you be asked before continuing?",
  }, step, key);

  let agentPicker = null;
  if (step.type === "agent") {
    const select = el("select", { "aria-label": "Agent" },
      el("option", { value: "" }, "Choose an agent…"),
      agentList.map((a) => el("option", { value: a.name }, a.name + "  (" + a.model + ")")));
    select.value = step.agent;
    select.addEventListener("change", () => { step.agent = select.value; draft.dirty = true; });
    agentPicker = field("Agent", select);
  }

  return el("div", { class: "step " + step.type },
    el("div", { class: "stephead" },
      el("strong", {}, index + 1 + "."), name, el("span", { class: "badge" }, stepTitle[step.type]),
      el("span", { class: "grow" }),
      el("button", { type: "button", title: "Move up", disabled: index === 0, onclick: () => move(index, -1) }, "↑"),
      el("button", { type: "button", title: "Move down", disabled: index === draft.steps.length - 1, onclick: () => move(index, 1) }, "↓"),
      el("button", { type: "button", title: "Remove step", disabled: draft.steps.length === 1,
        onclick: () => { draft.steps.splice(index, 1); changed(true); } }, "✕")),
    agentPicker,
    field(step.type === "agent" ? "Instruction to the agent" : "Question for you", box),
    inserts(box, step, key, index));
}

// startBox runs a saved workflow.
function startBox(workflowId) {
  const input = el("textarea", { rows: "2", placeholder: "Input for this run (what {{input}} stands for)" });
  const start = el("button", { class: "primary", type: "button" }, "Run workflow");
  act(start, async () => {
    if (!input.value.trim()) throw new Error("Enter an input first.");
    const run = await api("POST", "/v1/workflows/" + encodeURIComponent(workflowId) + "/runs", { input: input.value });
    location.hash = "workflows/" + run.id;
  });
  return el("div", { class: "runbox" }, field("Run it", input), start);
}

function editor(agentList) {
  const name = bound("input", { type: "text", placeholder: "my-workflow" }, draft, "name");
  const add = (type) => el("button", { type: "button", onclick: () => {
    draft.steps.push({ id: freeStepId(type), type, agent: "", input: "", message: "" });
    changed(true);
  } }, "+ " + stepTitle[type]);

  const notice = el("span", { class: "notice" }, draft.saved || "");
  const save = el("button", { class: "primary", type: "button", disabled: !isAdmin() }, "Save workflow");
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
    save.disabled = false;
  });

  let remove = null;
  if (draft.id && isAdmin()) {
    remove = act(el("button", { type: "button" }, "Delete workflow"), async () => {
      if (!window.confirm("Delete the workflow " + draft.name + "? Past runs are kept.")) return;
      await api("DELETE", "/v1/workflows/" + encodeURIComponent(draft.id));
      draft = null;
      location.hash = "workflows";
    });
  }

  return el("div", { class: "editor" },
    el("h2", {}, draft.id ? "Edit workflow" : "New workflow"),
    draft.id && startBox(draft.id),
    !agentList.length && el("p", { class: "card" }, "Create an agent first, on the Create tab."),
    field("Name", name),
    el("div", { class: "steps" }, draft.steps.map((step, i) => stepCard(step, i, agentList))),
    el("p", {}, add("agent"), add("approval")),
    el("p", {}, save, remove, " ", notice,
      !isAdmin() && el("span", { class: "muted" }, "To save, open the page with ./scripts/start.sh")));
}

async function showRunOfWorkflow(id) {
  const path = "/v1/workflow-runs/" + encodeURIComponent(id);
  const run = await api("GET", path);
  // Changes an agent step is waiting on are answered here, in place.
  const pending = {};
  for (const step of run.steps) {
    if (step.execution_state === "WAITING_FOR_APPROVAL") {
      const { approvals } = await api("GET", "/v1/executions/" + encodeURIComponent(step.execution_id) + "/approvals");
      pending[step.id] = approvals.filter((a) => a.state === "PENDING");
    }
  }
  draw(detail, [run, pending], () => {
    const finished = ["COMPLETED", "FAILED", "CANCELLED"].includes(run.state);
    return [
      el("h2", {}, run.name, " ", badge(run.state)),
      el("div", { class: "muted" }, run.id, " · ", time(run.created_at)),
      el("p", {},
        el("a", { href: "#workflows/" + run.workflow_id }, "Edit or run again"), "  ",
        !finished && act(el("button", {}, "Cancel run"), () => api("POST", path + "/cancel"))),
      el("h3", {}, "Input"), el("pre", {}, run.input),
      run.error && el("div", {}, el("h3", {}, "Error"), el("pre", {}, run.error)),
      el("h3", {}, "Steps"),
      el("div", { class: "steps" }, run.steps.map((step, i) => {
        const answer = (value) => () => api("POST", path + "/decision", { step: step.id, decision: value });
        const waiting = step.state === "WAITING_FOR_APPROVAL";
        const state = step.execution_state || step.state;
        return el("div", { class: "step " + step.type },
          el("div", { class: "stephead" }, el("strong", {}, i + 1 + ". " + step.id), badge(state),
            el("span", { class: "grow" }),
            step.execution_id && el("a", { href: "#runs/" + step.execution_id }, "Details")),
          waiting && el("pre", {}, step.prompt),
          waiting && decision(el("button", { class: "primary" }, "Approve"), answer("approve")),
          waiting && decision(el("button", {}, "Deny"), answer("deny")),
          (pending[step.id] || []).map((a) => {
            const decide = (value) => () =>
              api("POST", "/v1/approvals/" + encodeURIComponent(a.id) + "/decision", { decision: value });
            return el("div", { class: "card" },
              el("strong", {}, a.tool_name + " wants approval"),
              changeView(a.summary),
              decision(el("button", { class: "primary" }, "Approve"), decide("approve")),
              decision(el("button", {}, "Deny"), decide("deny")));
          }),
          step.execution_state === "RECOVERY_REQUIRED" && el("p", {}, "Open Details to say what happened."),
          step.type === "agent" && step.output && el("pre", {}, step.output));
      })),
    ];
  });
}

async function showWorkflows(id) {
  const [{ workflows }, { runs }, agentList] = await Promise.all(
    [api("GET", "/v1/workflows"), api("GET", "/v1/workflow-runs"), agents()]);
  draw(list, [workflows.map((w) => w.id), runs.map((r) => [r.id, r.state])], () => [
    el("a", { class: "item new" + (id === "new" ? " on" : ""), href: "#workflows/new" }, "+ New workflow"),
    workflows.length ? el("p", { class: "item muted" }, "Saved workflows") : null,
    ...workflows.map((w) =>
      el("a", { class: "item" + (w.id === id ? " on" : ""), href: "#workflows/" + w.id },
        el("div", {}, w.name), el("span", { class: "muted" }, w.steps.map((s) => s.id).join(" → ")))),
    runs.length ? el("p", { class: "item muted" }, "Runs") : null,
    ...runs.map((r) =>
      el("a", { class: "item" + (r.id === id ? " on" : ""), href: "#workflows/" + r.id },
        el("div", {}, r.name + ": " + r.input),
        badge(r.state), " ", el("span", { class: "muted" }, time(r.created_at)))),
  ]);

  if (id.startsWith("run_")) return showRunOfWorkflow(id);
  const definition = workflows.find((w) => w.id === id);
  if (id !== "new" && !definition) {
    return draw(detail, "none", () => el("p", { class: "muted" }, "Choose a workflow or a run, or make a new one."));
  }
  if (!draft || draft.key !== id) draft = newDraft(id, definition);
  draw(detail, [draft.version, agentList.map((a) => a.id)], () => editor(agentList));
}

// Create: only an admin session sees this, and the daemon enforces it.
const lines = (text) => text.split("\n").map((line) => line.trim()).filter(Boolean);

function field(title, node) {
  return el("div", {}, el("label", {}, title), node);
}
const text = (placeholder) => el("input", { type: "text", placeholder });
const area = (rows, placeholder) => el("textarea", { rows, placeholder });

// builder is a form whose result, or error, appears beside its button.
function builder(title, fields, button, work) {
  const notice = el("p", { class: "notice" });
  const submit = el("button", { class: "primary", type: "button" }, button);
  act(submit, async () => {
    notice.replaceChildren();
    notice.className = "notice";
    try {
      notice.replaceChildren(...[await work()].flat());
    } catch (error) {
      notice.className = "notice error";
      notice.textContent = error.message;
      throw error;
    } finally {
      submit.disabled = false;
    }
  });
  const form = el("form", {}, el("h2", {}, title), ...fields, submit, notice);
  form.addEventListener("submit", (event) => event.preventDefault());
  return form;
}

// Everything is filled in, so that saving works without typing. start.sh
// creates these folders.
const FOLDER = "~/Documents/new_folder";
const SKILLS = "~/Documents/new_folder_skills";
const COMMANDS = "~/Documents/new_folder_commands";
const READING = ["list_files", "read_file", "search_files"];

// What an agent can be allowed to do, in plain words.
const ABILITIES = [
  { key: "read", label: "Read files", tools: READING, on: true },
  { key: "write", label: "Create and edit files (asks you first)", tools: [...READING, "write_file", "edit_file"], on: true },
  { key: "memory", label: "Remember things between runs", tools: ["recall", "recall_runs", "remember"], on: true },
  { key: "web", label: "Read web pages (asks you first)", tools: ["web_fetch"] },
  { key: "git", label: "See git history", tools: ["git_log", "git_show"] },
  { key: "command", label: "Run a command (asks you first)", tools: ["run_command"] },
  { key: "skills", label: "Use skills", tools: ["load_skill"] },
];

let justSaved = ""; // The agent to select on the Runs tab.

function filled(node, value) {
  node.value = value;
  return node;
}

// Sites often answer on "www." too, which counts as a separate site.
const withWww = (hosts) => [...new Set(hosts.flatMap((h) => (h.startsWith("www.") ? [h] : [h, "www." + h])))];

function agentForm() {
  const name = filled(text("name"), "assistant");
  const model = el("select", {},
    el("option", { value: "groq:openai/gpt-oss-120b" }, "Groq (gpt-oss-120b)"),
    el("option", { value: "gemini:gemini-3.5-flash-lite" }, "Gemini (3.5 flash-lite)"));
  const boxes = {};
  for (const ability of ABILITIES) {
    boxes[ability.key] = el("input", { type: "checkbox", checked: !!ability.on });
  }

  const folder = filled(area(2), FOLDER);
  const hosts = filled(area(2), "example.com");
  const commands = filled(area(2), "count-words = /bin/sh count.sh");
  const commandDir = filled(text(""), COMMANDS);
  const skills = filled(text(""), SKILLS);
  const instructions = filled(area(2), "Use your tools to answer. Search the files before saying you do not know.");
  const writeFolder = area(2, "Leave empty to use the folder above");
  const mcp = area(2, "files/read_text_file");

  // A setting shows only when something ticked needs it.
  const settings = [
    [field("Folder it works in", folder), ["read", "write", "git"]],
    [field("Web sites it may read, one per line", hosts), ["web"]],
    [field("Commands, as name = program arguments", commands), ["command"]],
    [field("Folder the commands run in", commandDir), ["command"]],
    [field("Skills folder", skills), ["skills"]],
  ];
  const show = () => {
    for (const [node, keys] of settings) node.hidden = !keys.some((k) => boxes[k].checked);
  };
  for (const box of Object.values(boxes)) box.addEventListener("change", show);
  show();

  return builder("New agent", [
    field("Name", name), field("Model", model),
    el("label", {}, "What it can do"),
    el("div", {}, ABILITIES.map((a) => el("label", { class: "ability" }, boxes[a.key], a.label))),
    ...settings.map(([node]) => node),
    el("details", {}, el("summary", {}, "More options"),
      field("Instructions", instructions),
      field("Folders it may change, if different", writeFolder),
      field("MCP tools, as server/tool", mcp)),
  ], "Save agent", async () => {
    const has = (key) => boxes[key].checked;
    const tools = [...new Set(ABILITIES.filter((a) => has(a.key)).flatMap((a) => a.tools))];
    const folders = lines(folder.value);
    const changes = lines(writeFolder.value).length ? lines(writeFolder.value) : folders;
    // Editing a file requires being able to read it.
    const reads = [...new Set([...folders, ...(has("write") ? changes : [])])];
    const agent = await api("PUT", "/v1/agents", {
      name: name.value.trim(), model: model.value, instructions: instructions.value, tools,
      allowed_paths: has("read") || has("write") || has("git") ? reads : [],
      write_paths: has("write") ? changes : [],
      allowed_hosts: has("web") ? withWww(lines(hosts.value)) : [],
      commands: !has("command") ? [] : lines(commands.value).map((line) => {
        const at = line.indexOf("=");
        return { name: line.slice(0, at).trim(), argv: line.slice(at + 1).trim().split(/\s+/) };
      }),
      command_dir: has("command") ? commandDir.value.trim() : "",
      skills_dir: has("skills") ? skills.value.trim() : "",
      mcp_tools: lines(mcp.value),
    });
    justSaved = agent.id;
    return ["Saved " + agent.name + ". ", el("a", { href: "#runs" }, "Run it now →")];
  });
}

function serverForm() {
  const name = text("files");
  const command = area(4, "npx\n-y\n@modelcontextprotocol/server-filesystem\n~/Documents/notes");
  const readOnly = text("read_text_file, list_directory");
  return builder("Add an MCP server (this runs a program on your Mac)", [
    field("Name", name), field("Program and arguments, one per line", command),
    field("Tools that change nothing and need no approval, separated by commas", readOnly),
  ], "Add server", async () => {
    const server = { name: name.value.trim(), argv: lines(command.value),
      read_only: readOnly.value.split(",").map((t) => t.trim()).filter(Boolean) };
    await api("PUT", "/v1/mcp/servers", server);
    const { tools } = await api("GET", "/v1/mcp/servers/" + encodeURIComponent(server.name) + "/tools");
    return "Added. Tools: " + tools.map((t) => server.name + "/" + t.name).join(", ");
  });
}

async function showCreate() {
  const { servers } = await api("GET", "/v1/mcp/servers");
  draw(list, servers, () => [
    el("p", { class: "item muted" }, "MCP servers"),
    ...servers.map((s) => el("div", { class: "item" }, el("strong", {}, s.name),
      el("div", { class: "muted" }, s.argv.join(" ")),
      act(el("button", {}, "Remove"), () => api("DELETE", "/v1/mcp/servers/" + encodeURIComponent(s.name))))),
  ]);
  // Built once per visit, so typing is never lost.
  draw(detail, "forms", () => [agentForm(), el("details", {}, el("summary", {}, "Add an MCP server (advanced)"), serverForm())]);
}

const views = { runs: showRuns, agents: showAgents, workflows: showWorkflows, create: showCreate };

let busy = false, again = false;
async function refresh() {
  if (busy) { again = true; return; }
  busy = true;
  try {
    const { view, id } = route();
    for (const link of document.querySelectorAll("nav a")) link.classList.toggle("on", link.hash === "#" + view);
    if (!sessionStorage.getItem(KEY)) throw new Error("Not signed in. Run `aether ui` in a terminal.");
    document.getElementById("create-link").hidden = !sessionStorage.getItem(KEY + "-admin");
    await (views[view] || showRuns)(id);
    if (statusLine.dataset.offline) { statusLine.textContent = ""; delete statusLine.dataset.offline; }
  } catch (error) {
    statusLine.textContent = error.message;
    statusLine.dataset.offline = "1";
  }
  busy = false;
  if (again) { again = false; refresh(); }
}

window.addEventListener("hashchange", () => { shown.clear(); refresh(); });
signIn().then(() => { refresh(); setInterval(refresh, 1500); });
