// The ⌘K box: go anywhere by typing. It lists what to do, every agent,
// workflow and chat; Enter opens the one chosen, and the last line searches
// History for what was typed. Ctrl+K on other keyboards.

import { el } from "../core/dom.js";
import { api } from "../core/api.js";
import { refresh } from "../core/page.js";
import { icon } from "../parts/icons.js";
import { historySearch } from "../parts/search.js";

const ACTIONS = [
  ["New chat", "plus", "#chat"], ["Needs you", "approval", "#inbox"], ["Home", "home", "#home"],
  ["History", "clock", "#runs"], ["Search files", "search", "#search"], ["New agent", "agent", "#agents/new"], ["New workflow", "workflow", "#workflows/new"],
];
const SHOWN = 9;

let box = null;
let things = [];
let at = 0;

function choices(words) {
  const w = words.trim().toLowerCase();
  const found = w ? things.filter((t) => t.name.toLowerCase().includes(w) || t.kind.toLowerCase().startsWith(w)) : things;
  const out = found.slice(0, SHOWN);
  if (w) {
    out.push({ kind: "Search", name: "Search History for “" + words.trim() + "”", icon: "search", search: words.trim() });
    out.push({ kind: "Search", name: "Search files for “" + words.trim() + "”", icon: "search", href: "#search/" + encodeURIComponent(words.trim()) });
  }
  return out;
}

function draw() {
  const list = box.querySelector(".pal-list");
  const shown = choices(box.querySelector("input").value);
  at = Math.min(at, Math.max(shown.length - 1, 0));
  list.replaceChildren(...shown.map((t, i) => {
    const row = el("div", { class: "pal-row" + (i === at ? " on" : ""), role: "option", "aria-selected": String(i === at) },
      icon(t.icon, 15), el("span", { class: "name" }, t.name), el("span", { class: "kind" }, t.kind));
    row.addEventListener("mousemove", () => { if (at !== i) { at = i; draw(); } });
    row.addEventListener("click", () => go(t));
    return row;
  }));
  if (!shown.length) list.append(el("div", { class: "pal-none muted" }, "Nothing has that name."));
  box.shown = shown;
}

function go(t) {
  close();
  if (t.search != null) {
    historySearch.text = t.search;
    // History reads the search when it draws; already there, it draws again.
    if (location.hash === "#runs") refresh();
    else location.hash = "runs";
  } else {
    location.hash = t.href.slice(1);
  }
}

function close() {
  if (!box) return;
  box.remove();
  box = null;
}

async function open() {
  if (box) return close();
  const input = el("input", { type: "text", placeholder: "Go to an agent, workflow or chat, or search…", "aria-label": "Search Aether", autocomplete: "off", spellcheck: "false" });
  box = el("div", { class: "pal-back" },
    el("div", { class: "pal", role: "dialog", "aria-label": "Go to" },
      el("div", { class: "pal-field" }, icon("search", 17), input, el("kbd", {}, "esc")),
      el("div", { class: "pal-list", role: "listbox" })));
  box.addEventListener("mousedown", (e) => { if (e.target === box) close(); });
  input.addEventListener("input", () => { at = 0; draw(); });
  input.addEventListener("keydown", (e) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault();
      const n = box.shown.length;
      if (n) at = (at + (e.key === "ArrowDown" ? 1 : n - 1)) % n;
      draw();
    } else if (e.key === "Enter" && !e.isComposing) {
      e.preventDefault();
      if (box.shown[at]) go(box.shown[at]);
    } else if (e.key === "Escape") {
      close();
    }
  });
  document.body.append(box);
  input.focus();
  const actions = ACTIONS.map(([name, ico, href]) => ({ kind: "Go", name, icon: ico, href }));
  const mine = box;
  things = actions;
  at = 0;
  draw();
  // What there is to go to is read each time the box opens.
  try {
    const [{ agents }, { workflows }, { chats }] = await Promise.all(
      [api("GET", "/v1/agents"), api("GET", "/v1/workflows"), api("GET", "/v1/chats")]);
    // A box closed meanwhile, or opened again, is not this one to fill.
    if (box !== mine) return;
    things = actions.concat(
      agents.filter((a) => !a.model.startsWith("fake:")).map((a) => ({ kind: "Agent", name: a.name, icon: "agent", href: "#agents/" + a.id })),
      workflows.map((w) => ({ kind: "Workflow", name: w.name, icon: "workflow", href: "#workflows/" + w.id })),
      chats.map((c) => ({ kind: "Chat", name: c.title || "Untitled", icon: "ask", href: "#chat/" + c.id })));
    draw();
  } catch {
    // The actions still work without the daemon's lists.
  }
}

export function installPalette() {
  document.addEventListener("keydown", (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      open();
    }
  });
  const button = document.getElementById("palette-open");
  if (button) button.addEventListener("click", open);
}
