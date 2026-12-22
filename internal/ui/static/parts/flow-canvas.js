// The workflow drawn as a flow: when it starts, the steps one under another,
// the two answers of an if side by side, a loop's steps inside a box, and what
// runs when a step fails beneath it. Every gap has a + to add a step there,
// and a step can be dragged to another gap.

import { el, reveal } from "../core/dom.js";
import { icon } from "./icons.js";
import { PRESETS } from "./node-picker.js";
import { describeTrigger, holds, locate, problem } from "./workflow-model.js";
import { toolWords } from "./words.js";

const short = (text, n = 70) => {
  const t = String(text || "").replace(/\s+/g, " ").trim();
  return t.length > n ? t.slice(0, n - 1) + "…" : t;
};

// kindOf names a step as the builder shows it; a tool step made for a known
// job (a web request, a notification) shows as that job.
export function kindOf(ctx, step) {
  const preset = step.type === "tool" && PRESETS.find((p) => p.tool === step.tool);
  if (preset) return { name: preset.name, category: "action", icon: preset.key, description: preset.description };
  const k = ctx.kinds.find((x) => x.type === step.type);
  return { name: k ? k.name : step.type, category: k ? k.category : "control", icon: step.type, description: k ? k.description : "" };
}

const OPS = {
  equals: "=", not_equals: "≠", contains: "contains", not_contains: "does not contain", starts_with: "starts with",
  ends_with: "ends with", greater_than: ">", less_than: "<", is_empty: "is empty", is_not_empty: "is not empty",
};

function conditionText(step) {
  return step.rows.filter((r) => r.left.trim())
    .map((r) => short(r.left, 26) + " " + (OPS[r.op] || r.op) + (r.op.startsWith("is_") ? "" : " " + short(r.right, 20)))
    .join(step.mode === "any" ? " or " : " and ");
}

// summary is one line about what a step does, or "" if it is not set up.
export function summary(step) {
  switch (step.type) {
    case "agent": return step.agent && step.input.trim() ? step.agent + ": " + short(step.input, 60) : "";
    case "tool": {
      let args = {};
      try { args = JSON.parse(step.arguments || "{}"); } catch { /* shown without its arguments */ }
      const what = args.url || args.path || args.message || args.query || "";
      return step.agent && step.tool ? [step.agent, toolWords(step.tool), what && short(what, 40)].filter(Boolean).join(" · ") : "";
    }
    case "classify": {
      const kinds = step.options.split("\n").map((o) => o.trim()).filter(Boolean);
      return step.agent && kinds.length ? step.agent + " sorts into " + short(kinds.join(" / "), 40) : "";
    }
    case "parallel": {
      const named = step.branches.map((b) => b.workflow).filter(Boolean);
      return named.length ? "runs " + short(named.join(" + "), 50) + " at once" : "";
    }
    case "extract": return step.agent && step.fields.trim() ? step.agent + " takes out " + short(step.fields, 40) : "";
    case "workflow": return step.workflow ? "runs " + step.workflow + (step.input ? " with " + short(step.input, 30) : "") : "";
    case "set_variable": return step.name ? step.name + " = " + short(step.value, 40) : "";
    case "pick": return step.name && step.path ? step.name + " = " + step.path + " of " + short(step.value, 30) : "";
    case "split": return step.name ? step.name + " = " + short(step.value, 30) + " split " + (step.separator ? "at " + step.separator : "into lines") : "";
    case "join": return step.name ? step.name + " = " + short(step.value, 30) + " joined" : "";
    case "append": return step.name ? "add " + short(step.value, 30) + " to " + step.name : "";
    case "wait_url": return /^https:\/\/./.test(step.input) ? short(step.input.replace(/^https:\/\//, ""), 34) + " every " + (step.every || "15m") + (step.value ? ", until " + short(step.value, 20) : ", until it changes") : "";
    case "wait_file": return step.path ? "until " + short(step.path, 40) + " is there, up to " + (step.duration || "1h") : "";
    case "if_else": return conditionText(step) ? "if " + conditionText(step) : "";
    case "switch": return step.value.trim() ? "on " + short(step.value, 34) + " · " + step.cases.length + (step.cases.length === 1 ? " case" : " cases") : "";
    case "while": return conditionText(step) ? "while " + conditionText(step) + ", at most " + step.max_iterations + " times" : "";
    case "together": return step.body.length + " lanes at once";
    case "for_each": return step.items.trim() ? "each " + (step.as || "item") + " in " + short(step.items, 40) : "";
    case "approval": return step.message.trim() ? short(step.message, 50) + (step.approver.trim() ? " · asks " + step.approver.trim() : "") + (step.duration.trim() ? " · up to " + step.duration.trim() : "") : "";
    case "fail": return short(step.message, 60);
    case "ask": {
      const options = step.options.split("\n").map((o) => o.trim()).filter(Boolean);
      return step.message.trim() ? short(step.message, 40) + (options.length ? " · " + short(options.join(" / "), 30) : " · any answer") : "";
    }
    case "break": return "leaves the loop it is in";
    case "continue": return "goes on with the loop's next item";
    case "sleep_for": return step.duration ? "for " + step.duration : "";
    case "sleep_until": return step.until ? "until " + step.until : "";
    default: return "ends the run here";
  }
}

const summaryNode = (step) => {
  const text = summary(step);
  return text ? el("span", { class: "summary" }, text) : el("span", { class: "summary unset" }, problem(step) || "Not set up yet");
};

function activate(node, fn) {
  node.addEventListener("click", (e) => { e.stopPropagation(); fn(); });
  node.addEventListener("keydown", (e) => {
    if (e.target === node && (e.key === "Enter" || e.key === " ")) { e.preventDefault(); fn(); }
  });
}

// ctx: draft, kinds, selected, select(key), pick(list, index, anchor), move(uid, list, index)
export function flowchart(ctx) {
  return el("div", { class: "chart" },
    startNode(ctx),
    lane(ctx, ctx.draft.steps, "Steps"),
    el("div", { class: "endnode" }, icon("end", 13), "End"));
}

const startsText = (triggers) => ["By hand", ...triggers.map((t) => {
  const words = describeTrigger(t);
  return words[0].toUpperCase() + words.slice(1) + (t.enabled ? "" : " (off)");
})].join(" · ");

// The start node's icon follows the first trigger that is switched on.
const startIcon = (t) => (!t ? "start" : t.type === "webhook" ? "webhook" : t.type === "folder" ? "folder" : t.type === "mail" ? "mail_list" : t.type === "after" ? "workflow" : "sleep_for");

// refreshStart updates the start node while triggers are typed.
export function refreshStart(root, draft) {
  const s = root.querySelector(".node.trigger .summary");
  if (s) s.textContent = reveal(startsText(draft.triggers));
}

function startNode(ctx) {
  const timers = ctx.draft.triggers;
  const selected = ctx.selected === "trigger";
  const node = el("div", { class: "node trigger" + (selected ? " selected" : ""), role: "button", tabindex: 0,
    "aria-pressed": String(selected), "aria-label": "Trigger: when it starts" },
  el("span", { class: "chip-ico trigger" }, icon(startIcon(timers.find((t) => t.enabled)))),
  el("span", { class: "text" }, el("span", { class: "kname" }, "Trigger"), el("span", { class: "summary" }, startsText(timers))));
  activate(node, () => ctx.select("trigger"));
  return node;
}

function lane(ctx, list, label, title) {
  const items = [slot(ctx, list, 0)];
  list.forEach((step, i) => items.push(stepBlock(ctx, step), slot(ctx, list, i + 1)));
  return el("div", { class: "lane" + (list.length ? "" : " empty"), role: "group", "aria-label": label },
    title && el("div", { class: "lanetitle" }, title), items);
}

// The step being dragged, by uid.
let dragging = null;

function slot(ctx, list, index) {
  const empty = list.length === 0;
  const plus = el("button", { type: "button", class: "plus", "aria-label": "Add a step here", title: "Add a step here" },
    icon("plus", 13), empty && el("span", {}, "Add a step"));
  plus.addEventListener("click", (e) => { e.stopPropagation(); ctx.pick(list, index, plus); });
  const node = el("div", { class: "slot" + (empty ? " first" : "") }, plus);
  const allowed = () => {
    const from = dragging && locate(ctx.draft.steps, dragging);
    return from && !holds(from.step, list);
  };
  node.addEventListener("dragover", (e) => {
    if (!allowed()) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "move";
    node.classList.add("over");
  });
  node.addEventListener("dragleave", () => node.classList.remove("over"));
  node.addEventListener("drop", (e) => {
    node.classList.remove("over");
    if (!allowed()) return;
    e.preventDefault();
    ctx.move(dragging, list, index);
  });
  return node;
}

function stepBlock(ctx, step) {
  const parts = [stepNode(ctx, step)];
  if (step.type === "if_else") {
    parts.push(el("div", { class: "split" },
      lane(ctx, step.then, "If yes, in " + step.id, "If yes"),
      lane(ctx, step.else, "Otherwise, in " + step.id, "Otherwise")));
  } else if (step.type === "switch") {
    parts.push(el("div", { class: "split" },
      step.cases.map((c, i) => lane(ctx, c.steps, "Case " + (i + 1) + ", in " + step.id, c.match.trim() ? "= " + short(c.match, 24) : "Case " + (i + 1))),
      lane(ctx, step.else, "Otherwise, in " + step.id, "Otherwise")));
  } else if (step.type === "approval") {
    // Steps here run only when the answer is no; the run then goes on.
    parts.push(el("div", { class: "split denied" }, lane(ctx, step.else, "If denied, in " + step.id, "If denied")));
  } else if (step.type === "together") {
    // The lanes run side by side; the run goes on when every one is done.
    parts.push(el("div", { class: "split lanes" },
      step.body.map((l) => lane(ctx, l.body, "Lane " + l.id + ", in " + step.id, l.id))));
  } else if (step.type === "for_each" || step.type === "while") {
    parts.push(el("div", { class: "loopbody" },
      lane(ctx, step.body, "Repeat, in " + step.id, step.type === "for_each" ? "For each " + (step.as || "item") : "While it holds")));
  }
  if (step.undoing) {
    parts.push(el("div", { class: "onerror undo" }, lane(ctx, step.undo, "Undo " + step.id, "Undo " + step.id + " if the run fails later")));
  }
  if (step.handler) {
    parts.push(el("div", { class: "onerror" }, lane(ctx, step.on_error, "If " + step.id + " fails", "If " + step.id + " fails")));
  }
  return el("div", { class: "block " + step.type }, parts);
}

function badges(step) {
  const issue = problem(step);
  return el("span", { class: "badges" },
    Number(step.retry_max) > 0 && el("span", { class: "badge", title: "Tries again up to " + step.retry_max + " times" }, icon("retry", 12), String(step.retry_max)),
    issue && el("span", { class: "badge warn", title: issue }, icon("alert", 12)));
}

function stepNode(ctx, step) {
  const kind = kindOf(ctx, step);
  const issue = problem(step);
  const selected = ctx.selected === step.uid;
  const node = el("div", {
    class: "node " + kind.category + " " + step.type + (selected ? " selected" : "") + (issue ? " incomplete" : ""),
    role: "button", tabindex: 0, draggable: "true", "aria-pressed": String(selected),
    "aria-label": kind.name + " " + step.id, "data-uid": step.uid,
  },
  el("span", { class: "chip-ico " + kind.category }, icon(kind.icon)),
  el("span", { class: "text" }, el("span", { class: "kname" }, kind.name, el("span", { class: "sid" }, step.id)), summaryNode(step)),
  badges(step));
  activate(node, () => ctx.select(step.uid));
  node.addEventListener("dragstart", (e) => {
    dragging = step.uid;
    e.dataTransfer.effectAllowed = "move";
    e.dataTransfer.setData("text/plain", step.id);
    node.classList.add("dragging");
    document.body.classList.add("dragging-step");
  });
  node.addEventListener("dragend", () => {
    dragging = null;
    node.classList.remove("dragging");
    document.body.classList.remove("dragging-step");
  });
  return node;
}

// refreshNode updates one step on the canvas while its settings are typed,
// without redrawing the page (which would move the cursor).
export function refreshNode(root, step) {
  const node = root.querySelector('.node[data-uid="' + step.uid + '"]');
  if (!node) return;
  node.classList.toggle("incomplete", !!problem(step));
  const old = node.querySelector(".summary");
  if (old) old.replaceWith(summaryNode(step));
  node.querySelector(".badges")?.replaceWith(badges(step));
  const sid = node.querySelector(".sid");
  if (sid) sid.textContent = reveal(step.id);
}
