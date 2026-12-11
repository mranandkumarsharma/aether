"use strict";
// Everything from the daemon may contain text written by a model or a tool.
// It is only ever inserted as text: this file must never parse it as HTML.

const app = document.getElementById("app");
const list = document.getElementById("list");
const detail = document.getElementById("detail");
const statusLine = document.getElementById("status");
const KEY = "aether-session";

// ---- Building the page

// Characters that are invisible or reorder text are shown as escapes. Emoji
// joiners are left alone; approval text is already escaped by the daemon.
const deceptive = /(?![‍︀-️])[\p{Cf}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}]|[\u0000-\u0008\u000B-\u001F\u007F-\u009F]/gu;
const reveal = (value) => String(value).replace(deceptive, (c) => "\\u{" + c.codePointAt(0).toString(16).toUpperCase() + "}");

function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [name, value] of Object.entries(attrs || {})) {
    if (name.startsWith("on")) node.addEventListener(name.slice(2), value);
    else if (value !== false && value != null) node.setAttribute(name, value === true ? "" : value);
  }
  for (const child of children.flat()) {
    if (child != null && child !== false && child !== 0 && child !== "") {
      node.append(child instanceof Node ? child : reveal(child));
    }
  }
  return node;
}

// markdown lays out an answer. It builds elements from the text, so nothing in
// the answer can become a tag, a script, or a link.
function inline(text) {
  return text.split(/(`[^`]+`|\*\*[^*]+\*\*|\*[^*\s][^*]*\*)/).map((part) => {
    if (part.length > 2 && part.startsWith("`") && part.endsWith("`")) return el("code", {}, part.slice(1, -1));
    if (part.length > 4 && part.startsWith("**") && part.endsWith("**")) return el("strong", {}, part.slice(2, -2));
    if (part.length > 2 && part.startsWith("*") && part.endsWith("*")) return el("em", {}, part.slice(1, -1));
    return part ? reveal(part) : null;
  }).filter(Boolean).map((p) => (p instanceof Node ? p : document.createTextNode(p)));
}

function markdown(text) {
  const root = el("div", { class: "md" });
  const rows = String(text).split("\n");
  const isRow = (line) => /^\s*\|.*\|\s*$/.test(line);
  const cells = (line) => line.trim().slice(1, -1).split("|").map((c) => c.trim());
  const marker = /^\s*([-*•]|\d+[.)])\s+/;
  for (let i = 0; i < rows.length; ) {
    const line = rows[i];
    if (!line.trim()) { i++; continue; }
    if (line.trim().startsWith("```")) {
      const code = [];
      for (i++; i < rows.length && !rows[i].trim().startsWith("```"); i++) code.push(rows[i]);
      i++;
      root.append(el("pre", {}, el("code", {}, code.join("\n"))));
    } else if (/^#{1,6}\s/.test(line)) {
      root.append(el("h4", {}, inline(line.replace(/^#+\s+/, ""))));
      i++;
    } else if (isRow(line) && /^[\s|:-]+$/.test(rows[i + 1] || "-x")) {
      const table = el("table", {}, el("tr", {}, cells(line).map((c) => el("th", {}, inline(c)))));
      for (i += 2; i < rows.length && isRow(rows[i]); i++) {
        table.append(el("tr", {}, cells(rows[i]).map((c) => el("td", {}, inline(c)))));
      }
      root.append(table);
    } else if (marker.test(line)) {
      const items = el(/^\s*\d/.test(line) ? "ol" : "ul", {});
      for (; i < rows.length && marker.test(rows[i]); i++) {
        const nested = /^\s{2,}/.test(rows[i]) && items.childNodes.length > 0;
        items.append(el("li", { class: nested ? "sub" : null }, inline(rows[i].replace(marker, ""))));
      }
      root.append(items);
    } else if (line.startsWith(">")) {
      const quote = [];
      for (; i < rows.length && rows[i].startsWith(">"); i++) quote.push(rows[i].replace(/^>\s?/, ""));
      root.append(el("blockquote", {}, inline(quote.join(" "))));
    } else {
      const paragraph = el("p", {});
      for (let first = true; i < rows.length && rows[i].trim() && !marker.test(rows[i]) && !/^(#{1,6}\s|>|\s*```)/.test(rows[i]) && !isRow(rows[i]); i++, first = false) {
        if (!first) paragraph.append(el("br"));
        paragraph.append(...inline(rows[i]));
      }
      if (!paragraph.childNodes.length) { paragraph.append(...inline(rows[i])); i++; }
      root.append(paragraph);
    }
  }
  return root;
}

// ---- Talking to the daemon

async function api(method, path, body) {
  const headers = { Authorization: "Aether-Session " + sessionStorage.getItem(KEY) };
  if (body) headers["Content-Type"] = "application/json";
  const res = await fetch(path, { method, headers, body: body && JSON.stringify(body) });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401) throw new Error("Signed out. Run ./scripts/start.sh again.");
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

const isAdmin = () => !!sessionStorage.getItem(KEY + "-admin");
const enc = encodeURIComponent;

function route() {
  const [view, id] = location.hash.slice(1).split("/");
  return { view: view || "runs", id: id || "" };
}

// ---- Redrawing

// shown remembers what each pane holds, so unchanged data is not redrawn and
// buttons are not replaced under the pointer.
const shown = new Map();
function draw(pane, data, build) {
  const signature = JSON.stringify([route(), data]);
  if (shown.get(pane) === signature) return;
  const top = shown.has(pane) ? pane.scrollTop : 0;
  shown.set(pane, signature);
  pane.replaceChildren(...[build()].flat().filter(Boolean));
  pane.scrollTop = top;
}

// Sections you opened stay open when the page redraws.
const opened = new Set();
function folding(key, attrs, summary, ...children) {
  const node = el("details", { ...attrs, open: opened.has(key) }, el("summary", {}, summary), ...children);
  node.addEventListener("toggle", () => (node.open ? opened.add(key) : opened.delete(key)));
  return node;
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
    }
    button.disabled = false;
    refresh();
  });
  return button;
}

const button = (label, attrs) => el("button", { type: "button", ...attrs }, label);

// ---- Words for states and tools

const STATES = {
  QUEUED: ["Queued", "busy"], RUNNING: ["Working", "busy"], WAITING_FOR_MODEL: ["Thinking", "busy"],
  WAITING_FOR_TOOL: ["Using a tool", "busy"], WAITING_FOR_APPROVAL: ["Needs approval", "wait"],
  RECOVERY_REQUIRED: ["Needs a check", "wait"], COMPLETED: ["Done", "ok"], DONE: ["Done", "ok"],
  FAILED: ["Failed", "bad"], CANCELLED: ["Cancelled", ""], PENDING: ["Not started", ""],
  SUCCEEDED: ["Done", "ok"], DENIED: ["Denied", "bad"], UNKNOWN: ["Unknown", "wait"],
  REQUESTED: ["Requested", ""], AUTHORIZED: ["Approved", "busy"],
};
const stateOf = (state) => STATES[state] || [state, ""];
const pill = (state) => el("span", { class: "pill " + stateOf(state)[1] }, stateOf(state)[0]);
const dot = (state) => el("span", { class: "dot " + stateOf(state)[1], title: stateOf(state)[0] });
const finished = (state) => ["COMPLETED", "FAILED", "CANCELLED"].includes(state);

const TOOL_WORDS = {
  list_files: "Listed files", read_file: "Read a file", search_files: "Searched files", write_file: "Write a file",
  edit_file: "Edit a file", git_log: "Read git history", git_show: "Read a commit", recall: "Searched memory",
  recall_runs: "Searched earlier runs", remember: "Save to memory", web_fetch: "Read a web page",
  run_command: "Run a command", load_skill: "Loaded a skill",
};
const toolWords = (name) => TOOL_WORDS[name] || name.replace("__", " › ");

function subject(argumentsText) {
  try {
    const a = JSON.parse(argumentsText);
    return a.path || a.query || a.url || a.name || a.fact || a.commit || "";
  } catch {
    return "";
  }
}

function ago(value) {
  const seconds = (Date.now() - new Date(value)) / 1000;
  if (seconds < 60) return "just now";
  if (seconds < 3600) return Math.floor(seconds / 60) + " min ago";
  if (seconds < 86400) return Math.floor(seconds / 3600) + " h ago";
  return new Date(value).toLocaleDateString();
}

const modelName = (model) => model.replace(/^groq:(openai\/)?/, "Groq · ").replace(/^gemini:/, "Gemini · ");
const heading = (title, ...extra) => el("div", { class: "pagehead" }, el("h1", {}, title), el("span", { class: "grow" }), ...extra);
const empty = (title, text, ...actions) =>
  el("div", { class: "empty" }, el("h2", {}, title), el("p", {}, text), el("div", { class: "actions" }, actions));
const field = (title, node) => el("div", { class: "field" }, el("label", {}, title), node);
const lines = (text) => text.split("\n").map((line) => line.trim()).filter(Boolean);

function filled(node, value) {
  node.value = value;
  return node;
}
const textBox = (placeholder) => el("input", { type: "text", placeholder });
const area = (rows, placeholder) => el("textarea", { rows, placeholder });

// ---- Agents known to the page

const agentNames = new Map();
const modelOf = new Map();
// Test models are for the automated tests, not agents a person made to use.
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
      const a = await api("GET", "/v1/agents/" + enc(x.agent_id));
      agentNames.set(a.id, a.name);
      modelOf.set(a.id, a.model);
    }
  }
  return executions.filter((x) => !isTest(modelOf.get(x.agent_id)));
}

// ---- Approvals, shared by runs and workflows

function changeView(text) {
  const marked = /^(Create new file|Replace file)/.test(text);
  return el("pre", { class: "diff" }, text.split("\n").map((line, i) => {
    const kind = marked && i > 0 ? (line[0] === "+" ? "add" : line[0] === "-" ? "del" : "") : "";
    return el("div", { class: kind }, line || " ");
  }));
}

function approvalCard(approval) {
  const decide = (value) => () => api("POST", "/v1/approvals/" + enc(approval.id) + "/decision", { decision: value });
  return el("div", { class: "card attention" },
    el("h2", {}, "Allow this? " + toolWords(approval.tool_name)),
    changeView(approval.summary),
    el("div", { class: "actions" },
      decision(button("Approve", { class: "primary" }), decide("approve")),
      decision(button("Deny"), decide("deny"))));
}

// ---- Runs

let justSaved = ""; // An agent to preselect in the composer.
let composer;

function newRun(all) {
  if (!composer) {
    const select = el("select", { "aria-label": "Agent" });
    const input = area(4, "What should your agent do?");
    const start = button("Start run", { class: "primary" });
    act(start, async () => {
      if (!input.value.trim()) throw new Error("Write what the agent should do first.");
      const run = await api("POST", "/v1/agents/" + enc(select.value) + "/executions", { input: input.value });
      input.value = "";
      location.hash = "runs/" + run.id;
    });
    input.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) start.click();
    });
    const node = el("div", { class: "card" }, field("Agent", select), field("Task", input),
      el("div", { class: "actions" }, start, el("span", { class: "muted" }, "⌘ + Enter to start")));
    composer = { node, select, signature: "" };
  }
  const signature = all.map((a) => a.id).join();
  if (composer.signature !== signature) {
    composer.signature = signature;
    composer.select.replaceChildren(...all.map((a) => el("option", { value: a.id }, a.name + "  —  " + modelName(a.model))));
  }
  if (justSaved && all.some((a) => a.id === justSaved)) {
    composer.select.value = justSaved;
    justSaved = "";
  }
  return composer.node;
}

async function showRuns(id) {
  const all = await agents();
  const executions = await realRuns((await api("GET", "/v1/executions")).executions);
  draw(list, executions.map((x) => [x.id, x.state, ago(x.created_at)]), () => [
    el("a", { class: "button primary wideb", href: "#runs" }, "+ New run"),
    executions.length ? el("div", { class: "listhead" }, "History") : null,
    ...executions.map((x) =>
      el("a", { class: "item" + (x.id === id ? " on" : ""), href: "#runs/" + x.id },
        el("div", { class: "title" }, x.input),
        el("div", { class: "meta" }, dot(x.state), (agentNames.get(x.agent_id) || "removed") + " · " + ago(x.created_at)))),
  ]);

  if (id) return showRun(id);
  draw(detail, ["new", all.map((a) => a.id)], () => el("div", { class: "page" },
    heading("New run"),
    all.length
      ? newRun(all)
      : empty("No agents yet", "An agent decides what it may do. Create one to begin.",
          el("a", { class: "button primary", href: "#agents/new" }, "Create an agent"))));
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

function toolRow(call) {
  const body = call.error || call.output || "";
  return folding(call.id, { class: "tool" },
    [el("span", { class: "dot " + stateOf(call.state)[1] }), el("span", { class: "what" }, toolWords(call.name)),
      el("span", { class: "on-what" }, subject(call.arguments)),
      call.state !== "SUCCEEDED" && pill(call.state)],
    el("pre", {}, "Request: " + call.arguments + (body ? "\n\n" + body.slice(0, 4000) : "")));
}

async function showRun(id) {
  const path = "/v1/executions/" + enc(id);
  const [run, calls, approvals, events] = await Promise.all([
    api("GET", path),
    api("GET", path + "/tool-invocations").then((r) => r.tool_invocations),
    api("GET", path + "/approvals").then((r) => r.approvals),
    allEvents(path),
  ]);
  draw(detail, [run, calls, approvals, events.length], () => el("div", { class: "page" },
    el("div", { class: "pagehead" },
      el("h1", {}, agentNames.get(run.agent_id) || "Run"), pill(run.state), el("span", { class: "grow" }),
      !finished(run.state) && act(button("Cancel", { class: "danger" }), () => api("POST", path + "/cancel"))),
    el("div", { class: "you" }, run.input),
    calls.length ? el("div", { class: "activity" }, calls.map(toolRow)) : null,
    approvals.filter((a) => a.state === "PENDING").map(approvalCard),
    calls.filter((c) => c.state === "UNKNOWN").map((c) => {
      const resolve = (outcome) => () => api("POST", "/v1/tool-invocations/" + enc(c.id) + "/reconcile", { outcome });
      return el("div", { class: "card attention" },
        el("h2", {}, "Did this happen? " + toolWords(c.name)),
        el("p", {}, c.error || "The outcome is unknown. Check before answering."),
        c.observation && el("p", {}, c.observation),
        el("pre", {}, c.arguments),
        el("div", { class: "actions" },
          decision(button("It happened"), resolve("succeeded")),
          decision(button("It did not"), resolve("failed"))));
    }),
    run.output && el("div", { class: "card" }, markdown(run.output)),
    run.error && el("div", { class: "card" }, el("h2", {}, "It did not finish"), el("pre", {}, run.error)),
    folding(run.id + "-events", { class: "more" }, "Technical details",
      el("div", { class: "muted" }, run.id + " · " + new Date(run.created_at).toLocaleString()),
      el("table", { class: "events" }, events.map((e) => el("tr", {},
        el("td", {}, String(e.sequence)), el("td", {}, new Date(e.created_at).toLocaleTimeString()), el("td", {}, e.type)))))));
}

// ---- Agents

const FOLDER = "~/Documents/new_folder";
const SKILLS = "~/Documents/new_folder_skills";
const COMMANDS = "~/Documents/new_folder_commands";
const READING = ["list_files", "read_file", "search_files"];

// What an agent can be allowed to do, in plain words.
const ABILITIES = [
  { key: "read", label: "Read files", hint: "List, read and search", tools: READING, own: READING, on: true },
  { key: "write", label: "Create and edit files", hint: "Asks you first", tools: [...READING, "write_file", "edit_file"], own: ["write_file", "edit_file"], on: true },
  { key: "memory", label: "Remember things", hint: "Between runs", tools: ["recall", "recall_runs", "remember"], on: true },
  { key: "web", label: "Read web pages", hint: "Asks you first", tools: ["web_fetch"] },
  { key: "git", label: "See git history", hint: "Commits and changes", tools: ["git_log", "git_show"] },
  { key: "command", label: "Run a command", hint: "Asks you first", tools: ["run_command"] },
  { key: "skills", label: "Use skills", hint: "Your instructions", tools: ["load_skill"] },
];
const has = (agent, ability) => (ability.own || ability.tools).some((t) => agent.tools.includes(t));
const abilitiesOf = (agent) => ABILITIES.filter((a) => has(agent, a));

// Sites often answer on "www." too, which counts as a separate site.
const withWww = (hosts) => [...new Set(hosts.flatMap((h) => (h.startsWith("www.") ? [h] : [h, "www." + h])))];

// agentForm creates an agent, or a new version of an existing one.
function agentForm(existing) {
  const old = existing || {};
  const name = filled(textBox("name"), old.name || "assistant");
  if (existing) name.readOnly = true;
  const model = el("select", {},
    el("option", { value: "groq:openai/gpt-oss-120b" }, "Groq · gpt-oss-120b"),
    el("option", { value: "gemini:gemini-3.5-flash-lite" }, "Gemini · 3.5 flash-lite"));
  if (existing) {
    if (![...model.options].some((o) => o.value === old.model)) model.append(el("option", { value: old.model }, modelName(old.model)));
    model.value = old.model;
  }
  const boxes = {};
  for (const ability of ABILITIES) {
    boxes[ability.key] = el("input", { type: "checkbox", checked: existing ? has(old, ability) : !!ability.on });
  }
  const reads = old.allowed_paths || [], writes = old.write_paths || [];
  const folder = filled(area(2), existing ? (reads.length ? reads : writes).join("\n") || FOLDER : FOLDER);
  const hosts = filled(area(2), (old.allowed_hosts || ["example.com"]).join("\n"));
  const commands = filled(area(2), old.commands ? old.commands.map((c) => c.name + " = " + c.argv.join(" ")).join("\n") : "count-words = /bin/sh count.sh");
  const commandDir = filled(textBox(""), old.command_dir || COMMANDS);
  const skills = filled(textBox(""), old.skills_dir || SKILLS);
  const instructions = filled(area(3), existing ? old.instructions : "Use your tools to answer. Search the files before saying you do not know.");
  const writeFolder = filled(area(2, "Leave empty to use the folder above"),
    existing && reads.length && writes.join() !== reads.join() ? writes.join("\n") : "");
  const mcp = filled(area(2, "server/tool, one per line"), (old.mcp || []).map((t) => t.server + "/" + t.tool).join("\n"));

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

  const notice = el("span", { class: "notice" });
  const save = button(existing ? "Save changes" : "Create agent", { class: "primary" });
  act(save, async () => {
    notice.replaceChildren();
    notice.className = "notice";
    const on = (key) => boxes[key].checked;
    const tools = new Set();
    for (const ability of ABILITIES.filter((a) => on(a.key))) {
      // An ability left as it was keeps exactly the tools it had.
      const kept = existing && has(old, ability) ? ability.tools.filter((t) => old.tools.includes(t)) : ability.tools;
      kept.forEach((t) => tools.add(t));
    }
    const folders = lines(folder.value);
    const changes = lines(writeFolder.value).length ? lines(writeFolder.value) : folders;
    const reading = tools.has("read_file") || READING.some((t) => tools.has(t)) || on("git");
    try {
      const agent = await api("PUT", "/v1/agents", {
        name: name.value.trim(), model: model.value, instructions: instructions.value, tools: [...tools],
        // Editing a file requires being able to read it.
        allowed_paths: reading ? [...new Set([...folders, ...(on("write") ? changes : [])])] : [],
        write_paths: on("write") ? changes : [],
        allowed_hosts: on("web") ? (existing && old.allowed_hosts ? lines(hosts.value) : withWww(lines(hosts.value))) : [],
        commands: !on("command") ? [] : lines(commands.value).map((line) => {
          const at = line.indexOf("=");
          return { name: line.slice(0, at).trim(), argv: line.slice(at + 1).trim().split(/\s+/) };
        }),
        command_dir: on("command") ? commandDir.value.trim() : "",
        skills_dir: on("skills") ? skills.value.trim() : "",
        mcp_tools: lines(mcp.value),
      });
      justSaved = agent.id;
      shown.delete(detail);
      location.hash = "runs";
    } catch (error) {
      notice.className = "notice error";
      notice.textContent = error.message;
    }
  });

  return el("div", { class: "card" },
    el("div", { class: "two" }, field("Name", name), field("Model", model)),
    el("label", {}, "What it can do"),
    el("div", { class: "abilities" }, ABILITIES.map((a) =>
      el("label", { class: "ability" }, boxes[a.key], el("span", {}, a.label, el("span", {}, a.hint))))),
    settings.map(([node]) => node),
    folding("agent-more", { class: "more" }, "More options",
      field("Instructions", instructions),
      field("Folders it may change, if different", writeFolder),
      field("MCP tools", mcp)),
    el("div", { class: "actions" }, save, el("a", { class: "button", href: "#agents" }, "Cancel"), notice));
}

function agentCard(agent) {
  return el("div", { class: "card" },
    el("h2", {}, agent.name),
    el("p", { class: "muted" }, modelName(agent.model)),
    el("div", {}, abilitiesOf(agent).map((a) => el("span", { class: "chip" }, a.label)),
      agent.mcp && el("span", { class: "chip" }, "MCP"),
      agent.python_tools && agent.python_tools.length ? el("span", { class: "chip" }, "Python tools") : null),
    el("div", { class: "actions" },
      act(button("Run", { class: "primary" }), async () => { justSaved = agent.id; location.hash = "runs"; }),
      el("a", { class: "button", href: "#agents/" + agent.id }, "Details")));
}

async function showAgents(id) {
  const all = await agents();
  if (id === "new" || id.startsWith("edit-")) {
    const target = all.find((a) => "edit-" + a.id === id);
    // Built once, so that typing is never lost.
    return draw(detail, "form", () => el("div", { class: "page" },
      heading(target ? "Edit " + target.name : "New agent"),
      isAdmin() ? agentForm(target) : empty("Not allowed here", "Open the page with ./scripts/start.sh to create agents.")));
  }

  const agent = all.find((a) => a.id === id);
  if (!agent) {
    return draw(detail, ["grid", all.map((a) => a.id)], () => el("div", { class: "page broad" },
      heading("Agents", isAdmin() && el("a", { class: "button primary", href: "#agents/new" }, "+ New agent")),
      all.length ? el("div", { class: "grid" }, all.map(agentCard))
        : empty("No agents yet", "Create one and choose what it may do.",
            el("a", { class: "button primary", href: "#agents/new" }, "Create an agent"))));
  }

  const memories = (await api("GET", "/v1/agents/" + enc(id) + "/memories")).memories;
  draw(detail, [agent, memories], () => {
    const grant = (title, values) => values && values.length ? [el("h3", {}, title), el("pre", {}, values.join("\n"))] : [];
    const custom = agent.python_tools && agent.python_tools.length;
    return el("div", { class: "page" },
      el("p", {}, el("a", { href: "#agents" }, "← All agents")),
      heading(agent.name,
        act(button("Run", { class: "primary" }), async () => { justSaved = agent.id; location.hash = "runs"; }),
        isAdmin() && !custom ? el("a", { class: "button", href: "#agents/edit-" + agent.id }, "Edit") : null,
        isAdmin() && act(button("Remove", { class: "danger" }), async () => {
          if (!window.confirm("Remove the agent " + agent.name + "? Its memory is deleted; past runs are kept.")) return;
          await api("DELETE", "/v1/agents/" + enc(agent.id));
          location.hash = "agents";
        })),
      el("div", { class: "card" },
        el("div", { class: "muted" }, modelName(agent.model) + " · version " + agent.version),
        custom ? el("p", { class: "muted" }, "This agent has Python tools. Change it in its script.") : null,
        grant("Instructions", agent.instructions ? [agent.instructions] : []),
        grant("Tools", agent.tools),
        grant("May read", agent.allowed_paths),
        grant("May change, with approval", agent.write_paths),
        grant("Web sites", agent.allowed_hosts),
        grant("Commands", (agent.commands || []).map((c) => c.name + ": " + c.argv.join(" "))),
        grant("Skills folder", agent.skills_dir ? [agent.skills_dir] : []),
        grant("Memory", memories.map((m) => m.text))));
  });
}

// ---- Workflows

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

async function showWorkflowRun(id) {
  const path = "/v1/workflow-runs/" + enc(id);
  const run = await api("GET", path);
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

async function showWorkflows(id) {
  const [{ workflows }, { runs }, agentList] = await Promise.all(
    [api("GET", "/v1/workflows"), api("GET", "/v1/workflow-runs"), agents()]);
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

// ---- Connections (MCP servers)

function serverForm() {
  const name = textBox("files");
  const command = area(4, "npx\n-y\n@modelcontextprotocol/server-filesystem\n~/Documents/new_folder");
  const readOnly = textBox("read_text_file, list_directory");
  const notice = el("p", { class: "notice" });
  const add = button("Add server", { class: "primary" });
  act(add, async () => {
    notice.className = "notice";
    notice.textContent = "Starting the server…";
    try {
      const server = { name: name.value.trim(), argv: lines(command.value),
        read_only: readOnly.value.split(",").map((t) => t.trim()).filter(Boolean) };
      await api("PUT", "/v1/mcp/servers", server);
      const { tools } = await api("GET", "/v1/mcp/servers/" + enc(server.name) + "/tools");
      notice.textContent = "Added. Its tools: " + tools.map((t) => server.name + "/" + t.name).join(", ");
    } catch (error) {
      notice.className = "notice error";
      notice.textContent = error.message;
    }
  });
  return el("div", { class: "card" },
    el("h2", {}, "Add an MCP server"),
    el("p", { class: "muted" }, "This runs a program on your Mac, which can do whatever you can. Add only ones you trust."),
    field("Name", name), field("Program and arguments, one per line", command),
    field("Tools that change nothing and need no approval, separated by commas", readOnly),
    el("div", { class: "actions" }, add), notice);
}

async function showConnections() {
  if (!isAdmin()) {
    return draw(detail, "no", () => empty("Not allowed here", "Open the page with ./scripts/start.sh."));
  }
  const { servers } = await api("GET", "/v1/mcp/servers");
  // The form is kept, so that typing is never lost when the list changes.
  if (!shown.has(detail)) {
    draw(detail, "page", () => el("div", { class: "page" }, heading("Connections"),
      el("div", { id: "servers" }), serverForm()));
  }
  const box = document.getElementById("servers");
  if (box) {
    draw(box, servers, () => servers.map((s) => el("div", { class: "card" },
      el("div", { class: "pagehead" }, el("h2", {}, s.name), el("span", { class: "grow" }),
        act(button("Remove", { class: "danger" }), () => api("DELETE", "/v1/mcp/servers/" + enc(s.name)))),
      el("pre", {}, s.argv.join(" ")))));
  }
}

// ---- Keeping the page current

const views = { runs: showRuns, agents: showAgents, workflows: showWorkflows, connections: showConnections };
const WIDE = ["agents", "connections"];

let busy = false, again = false;
async function refresh() {
  if (busy) { again = true; return; }
  busy = true;
  try {
    const { view, id } = route();
    const current = views[view] ? view : "runs";
    app.classList.toggle("wide", WIDE.includes(current));
    for (const link of document.querySelectorAll("#nav a")) link.classList.toggle("on", link.hash === "#" + current);
    if (!sessionStorage.getItem(KEY)) throw new Error("Not signed in. Run ./scripts/start.sh in a terminal.");
    document.getElementById("connections-link").hidden = !isAdmin();
    await views[current](id);
    if (statusLine.dataset.offline) { statusLine.textContent = ""; delete statusLine.dataset.offline; }
  } catch (error) {
    statusLine.textContent = error.message;
    statusLine.dataset.offline = "1";
  }
  busy = false;
  if (again) { again = false; refresh(); }
}

window.addEventListener("hashchange", () => {
  shown.clear();
  statusLine.textContent = "";
  detail.replaceChildren();
  detail.scrollTop = 0;
  refresh();
});
signIn().then(() => { refresh(); setInterval(refresh, 1500); });
