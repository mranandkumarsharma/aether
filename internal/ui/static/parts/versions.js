// The versions a workflow has had: what each changed, and a way to load an
// earlier one into the editor. Saving it then makes a new version, so history is
// never rewritten.

import { button, el } from "../core/dom.js";
import { folding } from "../core/page.js";
import { ago } from "./words.js";

const NESTED = ["then", "else", "body", "on_error", "undo"];

// Every step by its id, without the steps inside it, which are listed on their own.
function flat(steps, out = new Map()) {
  for (const s of steps) {
    const own = { ...s };
    for (const n of NESTED) delete own[n];
    // A switch's cases count as changed only if their matches did.
    if (s.cases) own.cases = s.cases.map((c) => c.match);
    out.set(s.id, own);
    for (const n of NESTED) flat(s[n] || [], out);
    for (const c of s.cases || []) flat(c.steps || [], out);
  }
  return out;
}

const same = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);

// describeChanges says in words what a version changed from the one before it.
export function describeChanges(before, after) {
  if (!before) return ["The first version."];
  const was = flat(before.steps), now = flat(after.steps);
  const lines = [];
  const added = [...now.keys()].filter((id) => !was.has(id));
  const removed = [...was.keys()].filter((id) => !now.has(id));
  if (added.length) lines.push("Added " + added.join(", "));
  if (removed.length) lines.push("Removed " + removed.join(", "));
  for (const [id, step] of now) {
    if (!was.has(id)) continue;
    const old = was.get(id);
    const fields = [...new Set([...Object.keys(old), ...Object.keys(step)])].filter((k) => !same(old[k], step[k]));
    if (fields.length) lines.push("Changed " + id + " (" + fields.join(", ") + ")");
  }
  if (!lines.length && !same(before.steps, after.steps)) lines.push("Steps were moved or reordered");
  if (!same(before.params, after.params)) lines.push("Changed the params");
  if (!same(before.limits, after.limits)) lines.push("Changed the limits");
  if (!same(before.triggers, after.triggers)) lines.push("Changed the triggers");
  return lines.length ? lines : ["No change."];
}

// versionsPanel lists versions, newest first, each with what it changed.
// restore is called with the version to load into the editor.
export function versionsPanel(versions, restore) {
  return folding("versions-" + versions[0].name, { class: "more" }, "Versions (" + versions.length + ")",
    el("div", { class: "versions" }, versions.map((v, i) => el("div", { class: "version" },
      el("div", { class: "stephead" },
        el("strong", {}, "Version " + v.version), el("span", { class: "muted" }, i === 0 ? "newest" : ago(v.created_at)),
        el("span", { class: "grow" }),
        i > 0 && button("Load into the editor", { class: "quiet", onclick: () => restore(v) })),
      el("ul", { class: "muted" }, describeChanges(versions[i + 1], v).map((line) => el("li", {}, line)))))));
}
