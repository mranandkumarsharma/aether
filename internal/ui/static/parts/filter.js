// Finding a run in a long list: a box for words, and a choice of kind. The list
// itself is not redrawn while you type; items that do not match are hidden, so
// the box keeps its place.

import { el } from "../core/dom.js";
import { list } from "../core/page.js";

const KINDS = [
  ["all", "All"],
  ["needs", "Needs you"],
  ["going", "Going"],
  ["done", "Done"],
  ["failed", "Failed or cancelled"],
];

const MATCH = {
  needs: (state) => state === "WAITING_FOR_APPROVAL" || state === "RECOVERY_REQUIRED",
  going: (state) => ["CREATED", "QUEUED", "RUNNING", "WAITING_FOR_MODEL", "WAITING_FOR_TOOL"].includes(state),
  done: (state) => state === "COMPLETED",
  failed: (state) => state === "FAILED" || state === "CANCELLED",
};

// What was typed and chosen for each list, kept while the page is open.
const chosen = new Map();
// Where each list's items are: the list column unless said otherwise.
const roots = new Map();
const rootOf = (key) => (roots.get(key) || (() => list))();

function refilter(key) {
  // There is no bar until the list has something in it.
  if (!chosen.has(key)) return;
  const holder = rootOf(key);
  if (!holder) return;
  const { text, kind } = chosen.get(key);
  const words = text.toLowerCase().split(/\s+/).filter(Boolean);
  const counts = { all: 0, needs: 0, going: 0, done: 0, failed: 0 };
  let shown = 0;
  for (const item of holder.querySelectorAll("a.item[data-state]")) {
    const said = words.every((w) => item.dataset.text.includes(w));
    if (said) {
      counts.all++;
      for (const k of Object.keys(MATCH)) if (MATCH[k](item.dataset.state)) counts[k]++;
    }
    const found = (kind === "all" || MATCH[kind](item.dataset.state)) && said;
    item.hidden = !found;
    if (found) shown++;
  }
  const note = holder.querySelector(".nomatch");
  if (note) note.hidden = shown > 0 || !holder.querySelector("a.item[data-state]");
  for (const n of document.querySelectorAll('.filtertabs[data-key="' + key + '"] .tab')) {
    n.querySelector(".n").textContent = String(counts[n.dataset.kind]);
  }
}

// filterTabs is the same as filterBar, with the kinds as tabs that show how
// many of each there are. root gives the element that holds the items. With
// box false there is no box for words: the daemon has searched already.
const TABS = [["all", "All"], ["needs", "Needs you"], ["going", "Going"], ["done", "Done"], ["failed", "Failed"]];
export function filterTabs(key, root, { box: withBox = true } = {}) {
  if (!chosen.has(key)) chosen.set(key, { text: "", kind: "all" });
  roots.set(key, root);
  const now = chosen.get(key);
  const box = el("input", { type: "search", placeholder: "Search", "aria-label": "Search the list", "data-filter": key });
  box.value = now.text;
  box.addEventListener("input", () => { now.text = box.value; refilter(key); });
  const tabs = el("div", { class: "tabs", role: "group", "aria-label": "Show" });
  for (const [value, label] of TABS) {
    const tab = el("button", { type: "button", class: "tab" + (now.kind === value ? " on" : ""), "data-kind": value,
      "aria-pressed": String(now.kind === value) }, el("span", {}, label), el("span", { class: "n" }, ""));
    tab.addEventListener("click", () => {
      now.kind = value;
      for (const t of tabs.children) {
        t.classList.toggle("on", t === tab);
        t.setAttribute("aria-pressed", String(t === tab));
      }
      refilter(key);
    });
    tabs.append(tab);
  }
  return el("div", { class: "filtertabs", "data-key": key }, tabs, withBox && box);
}

// filterBar is the box and the choice for a list. Give each item of the list
// data-state and data-text (lower case words to search), then call applyFilter
// once the list has been drawn.
export function filterBar(key) {
  if (!chosen.has(key)) chosen.set(key, { text: "", kind: "all" });
  const now = chosen.get(key);
  const box = el("input", { type: "search", placeholder: "Search", "aria-label": "Search the list", "data-filter": key });
  box.value = now.text;
  box.addEventListener("input", () => { now.text = box.value; refilter(key); });
  const kind = el("select", { "aria-label": "Show" }, KINDS.map(([value, label]) => el("option", { value }, label)));
  kind.value = now.kind;
  kind.addEventListener("change", () => { now.kind = kind.value; refilter(key); });
  return el("div", { class: "filterbar" }, box, kind);
}

export const nothingMatches = () => el("p", { class: "muted nomatch", hidden: true }, "Nothing matches.");

// hadFocus says whether the search box of a list has the cursor, before the list
// is drawn again.
export const hadFocus = (key) => document.activeElement?.dataset?.filter === key;

// applyFilter hides what does not match, and puts the cursor back in the box if
// it was there when the list was drawn again.
export function applyFilter(key, hadCursor) {
  refilter(key);
  if (hadCursor) {
    const box = document.querySelector('input[data-filter="' + key + '"]');
    if (box) {
      box.focus();
      box.setSelectionRange(box.value.length, box.value.length);
    }
  }
}
