// The menu that opens from a "+" on the canvas: every kind of step, grouped,
// with a search box. It lives outside the page's panes, so redrawing them
// never closes it by accident.

import { el } from "../core/dom.js";
import { icon } from "./icons.js";

// Ready-made steps: a tool step with one tool and sample arguments, so the
// common jobs need no knowledge of tool names.
export const PRESETS = [
  { key: "web_fetch", type: "tool", tool: "web_fetch", category: "action", name: "Read a web page",
    description: "Fetch an https page and use its text. Needs an agent allowed to read that site.",
    arguments: { url: "https://" } },
  { key: "http_request", type: "tool", tool: "http_request", category: "action", name: "Send a web request",
    description: "POST, PUT, PATCH or DELETE to an https address you allow. Asks you before it sends.",
    arguments: { method: "POST", url: "https://", body: "{{input}}", content_type: "json" } },
  { key: "run_python", type: "tool", tool: "run_python", category: "action", name: "Run code",
    description: "A short Python program that works something out from its input. Sandboxed: no network, changes no file. Admins only.",
    arguments: { code: "import sys\n\ntext = sys.stdin.read()\nprint(len(text.split()), 'words')", input: "{{input}}" } },
  { key: "notify", type: "tool", tool: "notify", category: "action", name: "Show a notification",
    description: "A macOS notification with a title and a message.",
    arguments: { title: "Aether", message: "{{input}}" } },
];

const GROUPS = [["action", "Actions"], ["control", "Control"], ["blocking", "Wait and ask"]];

let open = null;

export function closePicker() {
  if (!open) return;
  open.node.remove();
  document.removeEventListener("mousedown", open.outside, true);
  const back = open.anchor;
  open = null;
  if (back && back.isConnected) back.focus();
}

// openPicker shows the menu under anchor; onPick gets a kind or a preset.
export function openPicker(anchor, kinds, onPick) {
  closePicker();
  const options = [
    ...kinds.filter((k) => k.category !== "trigger").map((k) => ({ key: k.type, type: k.type, category: k.category, name: k.name, description: k.description })),
    ...PRESETS,
  ];
  const search = el("input", { type: "search", placeholder: "Search steps", "aria-label": "Search steps", autocomplete: "off" });
  const list = el("div", { class: "options", role: "listbox", "aria-label": "Kinds of step" });
  const node = el("div", { class: "picker-pop", role: "dialog", "aria-label": "Add a step" },
    el("div", { class: "picker-search" }, icon("search", 15), search), list);
  let shown = [], active = 0;

  const choose = (option) => {
    closePicker();
    onPick(option);
  };
  const render = () => {
    const q = search.value.trim().toLowerCase();
    shown = options.filter((o) => !q || (o.name + " " + o.description + " " + o.key).toLowerCase().includes(q));
    active = Math.min(active, Math.max(0, shown.length - 1));
    const rows = [];
    for (const [category, title] of GROUPS) {
      const group = shown.filter((o) => o.category === category);
      if (!group.length) continue;
      rows.push(el("div", { class: "group" }, title));
      for (const o of group) {
        const i = shown.indexOf(o);
        rows.push(el("button", {
          type: "button", class: "option " + o.category + (i === active ? " active" : ""), role: "option",
          "aria-selected": String(i === active), "data-key": o.key,
          onclick: () => choose(o), onmousemove: () => { if (active !== i) { active = i; render(); } },
        }, el("span", { class: "chip-ico " + o.category }, icon(o.key, 16)),
        el("span", { class: "text" }, el("span", { class: "name" }, o.name), el("span", { class: "desc" }, o.description))));
      }
    }
    if (!shown.length) rows.push(el("p", { class: "muted", style: "padding:8px 12px" }, "No kind of step matches."));
    list.replaceChildren(...rows);
    const current = list.querySelector(".option.active");
    if (current) current.scrollIntoView({ block: "nearest" });
  };
  search.addEventListener("input", () => { active = 0; render(); });
  node.addEventListener("keydown", (e) => {
    if (e.key === "Escape") { e.preventDefault(); closePicker(); }
    else if (e.key === "ArrowDown") { e.preventDefault(); active = Math.min(shown.length - 1, active + 1); render(); }
    else if (e.key === "ArrowUp") { e.preventDefault(); active = Math.max(0, active - 1); render(); }
    else if (e.key === "Enter" && shown[active]) { e.preventDefault(); choose(shown[active]); }
  });

  document.body.append(node);
  const r = anchor.getBoundingClientRect();
  const width = 340, height = Math.min(440, window.innerHeight - 24);
  node.style.width = width + "px";
  node.style.maxHeight = height + "px";
  node.style.left = Math.max(12, Math.min(window.innerWidth - width - 12, r.left + r.width / 2 - width / 2)) + "px";
  node.style.top = (r.bottom + 6 + height > window.innerHeight ? Math.max(12, r.top - height - 6) : r.bottom + 6) + "px";
  const outside = (e) => { if (!node.contains(e.target) && e.target !== anchor) closePicker(); };
  document.addEventListener("mousedown", outside, true);
  open = { node, outside, anchor };
  render();
  search.focus();
}
