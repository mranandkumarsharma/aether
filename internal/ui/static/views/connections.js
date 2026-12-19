// The Connections screen: MCP servers, the programs that give agents more tools.

import { area, button, el, empty, field, heading, lines, textBox } from "../core/dom.js";
import { api, enc, isAdmin } from "../core/api.js";
import { act, detail, draw, forget, refresh } from "../core/page.js";
import { agents } from "../parts/agents.js";
import { icon } from "../parts/icons.js";

// Starting points: the reference MCP servers. Only tools that read are
// marked as changing nothing; fetch reaches the web, so each use asks first.
const PRESETS = [
  { key: "files", title: "Files", text: "Read and write files in one folder", name: "files",
    argv: ["npx", "-y", "@modelcontextprotocol/server-filesystem", "~/Documents/new_folder"],
    readOnly: ["read_text_file", "list_directory", "directory_tree", "search_files", "get_file_info", "list_allowed_directories"] },
  { key: "git", title: "Git", text: "A repository's history and changes", name: "git",
    argv: ["uvx", "mcp-server-git", "--repository", "~/Documents/project"],
    readOnly: ["git_status", "git_diff", "git_diff_staged", "git_diff_unstaged", "git_log", "git_show", "git_branch"] },
  { key: "fetch", title: "Fetch", text: "Web pages as text; asks each time", name: "fetch", argv: ["uvx", "mcp-server-fetch"], readOnly: [] },
  { key: "time", title: "Time", text: "The time anywhere, and conversions", name: "time", argv: ["uvx", "mcp-server-time"],
    readOnly: ["get_current_time", "convert_time"] },
  { key: "memory", title: "Memory", text: "A knowledge graph agents add to", name: "memory",
    argv: ["npx", "-y", "@modelcontextprotocol/server-memory"], readOnly: ["read_graph", "search_nodes", "open_nodes"] },
];

// The tools each server offers. Asking starts the server, so each is asked
// once while the page is open, or again when the person asks.
const toolsOf = new Map();

async function learnTools(name) {
  toolsOf.set(name, { loading: true });
  try {
    toolsOf.set(name, { tools: (await api("GET", "/v1/mcp/servers/" + enc(name) + "/tools")).tools });
  } catch (error) {
    toolsOf.set(name, { error: error.message });
  }
  refresh();
}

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
      toolsOf.set(server.name, { tools });
      notice.textContent = "Added, with " + tools.length + (tools.length === 1 ? " tool." : " tools.") + " Give them to an agent on its Edit page.";
    } catch (error) {
      notice.className = "notice error";
      notice.textContent = error.message;
    }
  });
  const pick = (p) => () => {
    name.value = p.name;
    command.value = p.argv.join("\n");
    readOnly.value = p.readOnly.join(", ");
    notice.className = "notice";
    notice.textContent = "Filled in for " + p.title + ". Change the folder or repository if you like, then add it.";
  };
  return el("section", { class: "card addserver" },
    el("h2", {}, "Add an MCP server"),
    el("p", { class: "muted" }, "This runs a program on your Mac, which can do whatever you can. Add only ones you trust."),
    el("div", { class: "presets", role: "group", "aria-label": "Start from" },
      PRESETS.map((p) => button([el("strong", {}, p.title), el("span", {}, p.text)], { class: "preset", onclick: pick(p) }))),
    field("Name", name), field("Program and arguments, one per line", command),
    field("Tools that change nothing and need no approval, separated by commas", readOnly),
    el("div", { class: "actions" }, add), notice);
}

function serverCard(s, users) {
  const known = toolsOf.get(s.name) || { loading: true };
  const readOnly = new Set(s.read_only || []);
  const tools = known.tools || [];
  return el("section", { class: "card servercard" },
    el("div", { class: "agenthead" }, el("span", { class: "chip-ico control" }, icon("plug", 17)),
      el("div", { class: "grow" }, el("h2", {}, s.name), el("code", { class: "argv", title: s.argv.join(" ") }, s.argv.join(" "))),
      act(button("Check tools", { class: "quiet" }), () => learnTools(s.name)),
      act(button("Remove", { class: "danger" }), () => api("DELETE", "/v1/mcp/servers/" + enc(s.name)))),
    el("dl", { class: "facts" },
      el("div", {}, el("dt", {}, "Tools"), el("dd", {}, known.loading ? "…" : known.error ? "–" : String(tools.length))),
      el("div", {}, el("dt", {}, "Change nothing"), el("dd", {}, String(readOnly.size))),
      el("div", {}, el("dt", {}, "Used by"), el("dd", {}, users.length ? users.length + (users.length === 1 ? " agent" : " agents") : "no agent"))),
    known.loading ? el("p", { class: "muted" }, "Starting it to see its tools…")
      : known.error ? el("p", { class: "notice error" }, "Could not start it: " + known.error)
        : el("div", { class: "toollist" }, tools.map((t) => el("span", { class: "chip" + (readOnly.has(t.name) ? " safe" : ""),
          title: (t.description || t.name) + (readOnly.has(t.name) ? " (changes nothing, no approval)" : " (asks first)") },
        icon(readOnly.has(t.name) ? "check" : "approval", 12), t.name))),
    Object.keys(s.secrets || {}).length > 0 && el("div", { class: "toollist" }, Object.entries(s.secrets).map(([env, item]) =>
      el("span", { class: "chip", title: env + " is read from the Keychain item " + item }, icon("key", 12), env))),
    users.length > 0 && el("p", { class: "muted users" }, "Used by ",
      users.flatMap((a, i) => [i > 0 && ", ", el("a", { href: "#agents/" + a.id }, a.name)])));
}

export async function showConnections() {
  if (!isAdmin()) {
    return draw(detail, "no", () => empty("Not allowed here", "Open the page with ./scripts/start.sh."));
  }
  const [{ servers }, all] = await Promise.all([api("GET", "/v1/mcp/servers"), agents()]);
  for (const s of servers) if (!toolsOf.has(s.name)) learnTools(s.name);
  // The form is kept, so that typing is never lost when the list changes.
  // Look for this screen's own list: one left while it was still loading may
  // have drawn here late.
  if (!document.getElementById("servers")) {
    forget(detail);
    draw(detail, "page", () => el("div", { class: "page broad" }, heading("Connections"),
      el("p", { class: "lede" }, "MCP servers give your agents more tools. Each is a program on this Mac that Aether starts when an agent needs it. " +
        "Aether's own tools already cover files, git, and the web."),
      el("div", { class: "connections" }, el("div", { id: "servers" }), serverForm())));
  }
  const box = document.getElementById("servers");
  if (box) {
    const usersOf = (name) => all.filter((a) => (a.mcp || []).some((t) => t.server === name));
    draw(box, [servers, [...toolsOf.entries()], all.map((a) => [a.id, a.mcp])], () => servers.length
      ? servers.map((s) => serverCard(s, usersOf(s.name)))
      : el("section", { class: "card" }, el("div", { class: "empty" }, el("div", { class: "art" }, icon("plug", 26)),
        el("h2", {}, "No servers yet"), el("p", {}, "Pick a starting point on the right, or describe your own server."))));
  }
}
