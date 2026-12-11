// The Connections screen: MCP servers.

import { area, button, el, empty, field, heading, lines, textBox } from "../core/dom.js";
import { api, enc, isAdmin } from "../core/api.js";
import { act, detail, draw, forget } from "../core/page.js";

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

export async function showConnections() {
  if (!isAdmin()) {
    return draw(detail, "no", () => empty("Not allowed here", "Open the page with ./scripts/start.sh."));
  }
  const { servers } = await api("GET", "/v1/mcp/servers");
  // The form is kept, so that typing is never lost when the list changes.
  // Look for this screen's own list: one left while it was still loading may
  // have drawn here late.
  if (!document.getElementById("servers")) {
    forget(detail);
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
