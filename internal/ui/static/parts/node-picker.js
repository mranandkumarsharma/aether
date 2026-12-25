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
    arguments: { title: "Aether", message: "{{input}}", phone: false } },
  // The Mac's own apps. The agent needs the matching ability; anything that
  // adds or changes something asks first.
  { key: "reminders_add", group: "mac", type: "tool", tool: "reminders_add", category: "action", name: "Add a reminder",
    description: "To the Reminders app, with a due date and list if you like. Asks first.",
    arguments: { title: "{{input}}", due: "tomorrow 9:00", list: "" } },
  { key: "reminders_list", group: "mac", type: "tool", tool: "reminders_list", category: "action", name: "Get my reminders",
    description: "The reminders not yet done, with due dates, from one list or all.",
    arguments: { list: "" } },
  { key: "calendar_add", group: "mac", type: "tool", tool: "calendar_add", category: "action", name: "Add a calendar event",
    description: "To the Calendar app, with a start, an end, and notes. Asks first.",
    arguments: { title: "{{input}}", start: "tomorrow 10:00", end: "", calendar: "" } },
  { key: "calendar_list", group: "mac", type: "tool", tool: "calendar_list", category: "action", name: "Get my calendar",
    description: "Today's events, or the next few days', such as for a morning brief.",
    arguments: { days: 1 } },
  { key: "calendar_update", group: "mac", type: "tool", tool: "calendar_update", category: "action", name: "Change a calendar event",
    description: "A new title, time or notes for an event, by the id Get my calendar shows. Asks first.",
    arguments: { id: "", title: "", start: "", end: "" } },
  { key: "calendar_delete", group: "mac", type: "tool", tool: "calendar_delete", category: "action", name: "Delete a calendar event",
    description: "By the id Get my calendar shows. Asks first, showing the event.",
    arguments: { id: "" } },
  { key: "calendar_free", group: "mac", type: "tool", tool: "calendar_free", category: "action", name: "Find free time",
    description: "The gaps between events on one day, within the hours you give.",
    arguments: { day: "today", from: "9:00", to: "18:00", minutes: 30 } },
  { key: "notes_add", group: "mac", type: "tool", tool: "notes_add", category: "action", name: "Make a note",
    description: "A new note in the Notes app. Asks first.",
    arguments: { title: "From Aether", body: "{{input}}", folder: "" } },
  { key: "mail_draft", group: "mac", type: "tool", tool: "mail_draft", category: "action", name: "Draft an email",
    description: "Opens a new email in Mail, ready for you to read and send. Never sent by itself.",
    arguments: { to: "", subject: "{{input}}", body: "" } },
  { key: "mail_send", group: "mac", type: "tool", tool: "mail_send", category: "action", name: "Send an email",
    description: "Sends from Mail once you approve the exact message. Cannot be taken back.",
    arguments: { to: "", cc: "", subject: "{{input}}", body: "" } },
  { key: "mail_list", group: "mac", type: "tool", tool: "mail_list", category: "action", name: "Get my mail",
    description: "Your Gmail inbox, newest first: sender, subject and when. Search by sender or subject.",
    arguments: { from: "", subject: "", days: 1, unread: true, limit: 20 } },
  { key: "mail_read", group: "mac", type: "tool", tool: "mail_read", category: "action", name: "Read an email",
    description: "One message's text, by its number from Get my mail. Marked as from outside.",
    arguments: { id: 0 } },
  { key: "clipboard_copy", group: "mac", type: "tool", tool: "clipboard_copy", category: "action", name: "Copy to the clipboard",
    description: "Puts text on the clipboard, ready to paste.",
    arguments: { text: "{{input}}" } },
  { key: "open_link", group: "mac", type: "tool", tool: "open_link", category: "action", name: "Open a link or app",
    description: "Opens a web address in the browser, or an app by name. Asks first.",
    arguments: { url: "https://" } },
  { key: "speak", group: "mac", type: "tool", tool: "speak", category: "action", name: "Say it aloud",
    description: "The Mac reads the text aloud.",
    arguments: { text: "{{input}}" } },
];

const GROUPS = [["action", "Actions"], ["mac", "Your Mac"], ["control", "Control"], ["blocking", "Wait and ask"]];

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
    ...kinds.filter((k) => k.category !== "trigger" && k.type !== "lane").map((k) => ({ key: k.type, type: k.type, category: k.category, name: k.name, description: k.description })),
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
      const group = shown.filter((o) => (o.group || o.category) === category);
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
