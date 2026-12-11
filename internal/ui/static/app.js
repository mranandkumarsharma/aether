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
async function agents() {
  const { agents } = await api("GET", "/v1/agents");
  for (const a of agents) agentNames.set(a.id, a.name);
  return agents;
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
  return form.node;
}

async function showRuns(id) {
  const all = await agents();
  const { executions } = await api("GET", "/v1/executions");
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
    ];
  });
}

let flowForm;
function workflowForm(all) {
  if (!flowForm) {
    const select = el("select", {});
    const input = el("textarea", { rows: "3", placeholder: "Input for the workflow" });
    const start = el("button", { class: "primary", type: "button" }, "Start workflow");
    act(start, async () => {
      if (!input.value.trim()) throw new Error("Enter an input first.");
      const run = await api("POST", "/v1/workflows/" + encodeURIComponent(select.value) + "/runs", { input: input.value });
      input.value = "";
      start.disabled = false;
      location.hash = "workflows/" + run.id;
    });
    flowForm = { node: el("form", {}, select, input, start), select, signature: "" };
    flowForm.node.addEventListener("submit", (event) => event.preventDefault());
  }
  const signature = all.map((w) => w.id).join();
  if (flowForm.signature !== signature) {
    flowForm.signature = signature;
    flowForm.select.replaceChildren(...all.map((w) => el("option", { value: w.id }, w.name + "  (" + w.steps.length + " steps)")));
  }
  return flowForm.node;
}

async function showWorkflows(id) {
  const [{ workflows }, { runs }] = await Promise.all([api("GET", "/v1/workflows"), api("GET", "/v1/workflow-runs")]);
  if (!flowForm || !list.contains(flowForm.node) || flowForm.signature !== workflows.map((w) => w.id).join()) shown.delete(list);
  draw(list, runs.map((r) => [r.id, r.state]), () => [
    workflows.length ? workflowForm(workflows) : el("p", { class: "item muted" }, "Add one with `aether workflow add FILE.json`."),
    ...runs.map((r) =>
      el("a", { class: "item" + (r.id === id ? " on" : ""), href: "#workflows/" + r.id },
        el("div", {}, r.name + ": " + r.input),
        badge(r.state), " ", el("span", { class: "muted" }, time(r.created_at)))),
  ]);
  if (!id) return draw(detail, "none", () => el("p", { class: "muted" }, "Choose a run, or start one."));

  const path = "/v1/workflow-runs/" + encodeURIComponent(id);
  const run = await api("GET", path);
  draw(detail, run, () => {
    const finished = ["COMPLETED", "FAILED", "CANCELLED"].includes(run.state);
    return [
      el("h2", {}, run.name, " ", badge(run.state)),
      el("div", { class: "muted" }, run.id, " · ", time(run.created_at)),
      !finished && el("p", {}, act(el("button", {}, "Cancel workflow"), () => api("POST", path + "/cancel"))),
      el("h3", {}, "Input"), el("pre", {}, run.input),
      run.error && el("div", {}, el("h3", {}, "Error"), el("pre", {}, run.error)),
      el("h3", {}, "Steps"),
      ...run.steps.map((step, i) => {
        const decide = (decision) => () => api("POST", path + "/decision", { step: step.id, decision });
        const waiting = step.state === "WAITING_FOR_APPROVAL";
        const state = step.execution_state || step.state;
        return el("div", { class: waiting ? "card" : "" },
          el("p", {}, el("strong", {}, i + 1 + ". " + step.id), " ", badge(state), " ",
            step.execution_id && el("a", { href: "#runs/" + step.execution_id },
              step.execution_state === "WAITING_FOR_APPROVAL" || step.execution_state === "RECOVERY_REQUIRED"
                ? "Open to respond" : "Open run")),
          waiting && el("pre", {}, step.prompt),
          waiting && decision(el("button", { class: "primary" }, "Approve"), decide("approve")),
          waiting && decision(el("button", {}, "Deny"), decide("deny")),
          step.type === "agent" && step.output && el("pre", {}, step.output));
      }),
    ];
  });
}

// Create: only an admin session sees this, and the daemon enforces it.
const TOOLS = ["list_files", "read_file", "search_files", "write_file", "edit_file", "git_log", "git_show",
  "recall", "recall_runs", "remember", "web_fetch", "run_command", "load_skill"];
const lines = (text) => text.split("\n").map((line) => line.trim()).filter(Boolean);

function field(title, node) {
  return el("div", {}, el("label", {}, title), node);
}
const text = (placeholder) => el("input", { type: "text", placeholder });
const area = (rows, placeholder) => el("textarea", { rows, placeholder });

function builder(title, fields, button, work) {
  const notice = el("p", { class: "notice" });
  const submit = el("button", { class: "primary", type: "button" }, button);
  act(submit, async () => {
    notice.textContent = "";
    notice.textContent = await work();
    submit.disabled = false;
  });
  const form = el("form", {}, el("h2", {}, title), ...fields, submit, notice);
  form.addEventListener("submit", (event) => event.preventDefault());
  return form;
}

function agentForm() {
  const name = text("my-agent");
  const model = el("select", {}, ["groq:openai/gpt-oss-120b", "gemini:gemini-3.5-flash-lite", "fake:echo"]
    .map((m) => el("option", { value: m }, m)));
  const instructions = area(2, "How the agent should behave (optional)");
  const boxes = TOOLS.map((tool) => el("input", { type: "checkbox", value: tool }));
  const read = area(2, "~/Documents/notes");
  const write = area(2, "~/Documents/drafts");
  const hosts = area(1, "example.com");
  const commands = area(2, "tests = go test ./...");
  const commandDir = text("~/Documents/my-project");
  const skills = text("~/Documents/skills");
  const mcp = area(2, "files/read_text_file");
  return builder("New agent", [
    field("Name", name), field("Model", model), field("Instructions", instructions),
    el("label", {}, "Tools"),
    el("div", {}, TOOLS.map((tool, i) => el("label", { class: "check" }, boxes[i], tool))),
    field("Folders it may read, one per line", read),
    field("Folders it may change, with your approval", write),
    field("Web sites for web_fetch", hosts),
    field("Commands for run_command, as name = program arguments", commands),
    field("Folder the commands run in", commandDir),
    field("Skills folder for load_skill", skills),
    field("MCP tools, as server/tool", mcp),
  ], "Save agent", async () => {
    const agent = await api("PUT", "/v1/agents", {
      name: name.value.trim(), model: model.value, instructions: instructions.value,
      tools: boxes.filter((b) => b.checked).map((b) => b.value),
      allowed_paths: lines(read.value), write_paths: lines(write.value),
      allowed_hosts: lines(hosts.value),
      commands: lines(commands.value).map((line) => {
        const at = line.indexOf("=");
        return { name: line.slice(0, at).trim(), argv: line.slice(at + 1).trim().split(/\s+/) };
      }),
      command_dir: commandDir.value.trim(), skills_dir: skills.value.trim(),
      mcp_tools: lines(mcp.value),
    });
    return "Saved " + agent.name + " (version " + agent.version + "). Start it from the Runs tab.";
  });
}

function workflowBuilder(agentNames) {
  // The starting text uses your own agents.
  const [first = "your-agent", second = first] = agentNames;
  const definition = area(12, "");
  definition.value = JSON.stringify({
    name: "my-workflow",
    steps: [
      { id: "find", type: "agent", agent: first, input: "Find information about {{input}}" },
      { id: "check", type: "approval", message: "Continue with this?\n{{steps.find.output}}" },
      { id: "finish", type: "agent", agent: second, input: "Write a short report from:\n{{steps.find.output}}" },
    ],
  }, null, 2);
  return builder("New workflow", [field("Definition (JSON)", definition)], "Save workflow", async () => {
    const saved = await api("PUT", "/v1/workflows", JSON.parse(definition.value));
    return "Saved " + saved.name + " (version " + saved.version + "). Start it from the Workflows tab.";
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
  const mine = (await agents()).map((a) => a.name);
  const { servers } = await api("GET", "/v1/mcp/servers");
  draw(list, servers, () => [
    el("p", { class: "item muted" }, "MCP servers"),
    ...servers.map((s) => el("div", { class: "item" }, el("strong", {}, s.name),
      el("div", { class: "muted" }, s.argv.join(" ")),
      act(el("button", {}, "Remove"), () => api("DELETE", "/v1/mcp/servers/" + encodeURIComponent(s.name))))),
  ]);
  // Built once per visit, so typing is never lost.
  draw(detail, "forms", () => [agentForm(), workflowBuilder(mine), serverForm()]);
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
