// The page's three panes, and redrawing them as data changes.

import { el } from "./dom.js";

export const app = document.getElementById("app");
export const list = document.getElementById("list");
export const detail = document.getElementById("detail");
const statusLine = document.getElementById("status");

export function route() {
  const [view, id] = location.hash.slice(1).split("/");
  return { view: view || "runs", id: id || "" };
}

// shown remembers what each pane holds, so unchanged data is not redrawn and
// buttons are not replaced under the pointer.
const shown = new Map();
export function draw(pane, data, build) {
  const signature = JSON.stringify([route(), data]);
  if (shown.get(pane) === signature) return;
  const top = shown.has(pane) ? pane.scrollTop : 0;
  const typing = focusOf(pane);
  shown.set(pane, signature);
  pane.replaceChildren(...[build()].flat().filter(Boolean));
  pane.scrollTop = top;
  if (typing) refocus(pane, typing);
}

// A field you are typing in keeps the focus and the cursor when its pane is
// redrawn, so that no keystroke goes into a box that no longer exists. Fields
// are matched by their label (or placeholder) and their place among the fields
// with that label.
const FIELDS = "input, textarea, select";
const fieldKey = (node) => node.getAttribute("aria-label") || node.getAttribute("placeholder") || node.name || "";

function focusOf(pane) {
  const active = document.activeElement;
  if (!active || !pane.contains(active) || !active.matches(FIELDS)) return null;
  const key = fieldKey(active);
  if (!key) return null;
  const same = [...pane.querySelectorAll(FIELDS)].filter((n) => fieldKey(n) === key);
  let range = null;
  try { range = [active.selectionStart, active.selectionEnd]; } catch { /* not a text field */ }
  return { key, index: same.indexOf(active), range };
}

function refocus(pane, { key, index, range }) {
  const same = [...pane.querySelectorAll(FIELDS)].filter((n) => fieldKey(n) === key);
  const again = same[index];
  if (!again) return;
  again.focus({ preventScroll: true });
  if (range && range[0] != null) {
    try { again.setSelectionRange(range[0], range[1]); } catch { /* not a text field */ }
  }
}

// Sections you opened stay open when the page redraws.
const opened = new Set();
export function folding(key, attrs, summary, ...children) {
  const node = el("details", { ...attrs, open: opened.has(key) }, el("summary", {}, summary), ...children);
  node.addEventListener("toggle", () => (node.open ? opened.add(key) : opened.delete(key)));
  return node;
}

// forget makes the next draw of a pane happen even with unchanged data.
export const forget = (pane) => shown.delete(pane);

const ARM_MS = 800;

// decision is act for a button that answers a question. It works only after it
// has been on screen briefly, so that a second click cannot answer the next
// question unread.
export const decision = (button, work) => act(button, work, ARM_MS);

export function act(button, work, armMs = 0) {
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

// ---- Keeping the page current

let render = async () => {};
let busy = false, again = false;
export async function refresh() {
  if (busy) { again = true; return; }
  busy = true;
  try {
    await render();
    if (statusLine.dataset.offline) { statusLine.textContent = ""; delete statusLine.dataset.offline; }
  } catch (error) {
    statusLine.textContent = error.message;
    statusLine.dataset.offline = "1";
  }
  busy = false;
  if (again) { again = false; refresh(); }
}

// start shows what show() draws, and keeps it current.
export function start(show) {
  render = show;
  window.addEventListener("hashchange", () => {
    shown.clear();
    statusLine.textContent = "";
    detail.replaceChildren();
    detail.scrollTop = 0;
    refresh();
  });
  // Nothing is asked for while the tab cannot be seen.
  document.addEventListener("visibilitychange", () => { if (!document.hidden) refresh(); });
  refresh();
  setInterval(() => { if (!document.hidden) refresh(); }, 1500);
}
