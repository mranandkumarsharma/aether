// Asking the user to allow a change, shared by runs and workflows.

import { area, button, el } from "../core/dom.js";
import { api, enc } from "../core/api.js";
import { act, decision } from "../core/page.js";
import { toolWords } from "./words.js";

function changeView(text) {
  const marked = /^(Create new file|Replace file)/.test(text);
  return el("pre", { class: "diff" }, text.split("\n").map((line, i) => {
    const kind = marked && i > 0 ? (line[0] === "+" ? "add" : line[0] === "-" ? "del" : "") : "";
    return el("div", { class: kind }, line || " ");
  }));
}

// ruleWords say what a rule allows: "Make a note for helper", "Read a page
// of github.com for any agent".
export function ruleWords(rule) {
  return toolWords(rule.tool) + (rule.host ? " on " + rule.host : "") + " for " + (rule.agent || "any agent");
}

export function approvalCard(approval) {
  const decide = (value) => () => api("POST", "/v1/approvals/" + enc(approval.id) + "/decision", { decision: value });
  // A rule lets such calls run without asking for 30 days, but never in a
  // run that has read text from outside.
  const always = approval.rule && decision(button("Always allow", {
    title: "Allow this, and from now on, for 30 days: " + ruleWords(approval.rule) + ". Never in a run that has read a mail or a web page.",
  }), async () => {
    await api("POST", "/v1/rules", approval.rule);
    await decide("approve")();
  });
  return el("div", { class: "card attention" },
    el("h2", {}, "Allow this? " + toolWords(approval.tool_name)),
    changeView(approval.summary),
    el("div", { class: "actions" },
      decision(button("Approve", { class: "primary" }), decide("approve")),
      always,
      decision(button("Deny"), decide("deny"))),
    approval.rule && el("p", { class: "muted" }, "Always allow: this, and from now on " + ruleWords(approval.rule).toLowerCase() + ", for 30 days."));
}

// rulesList shows the rules that let calls run without asking, each with a
// way to remove it.
export function rulesList(list) {
  if (!list.length) return null;
  return el("div", { class: "card" },
    el("h2", {}, "Allowed without asking"),
    el("p", { class: "muted" }, "Never in a run that has read a mail or a web page; sending and deleting always ask."),
    el("ul", { class: "rules" }, list.map((r) => el("li", {},
      el("span", {}, ruleWords(r) + ", until " + new Date(r.until).toLocaleDateString() + (r.uses ? ", used " + r.uses + (r.uses === 1 ? " time" : " times") : "")),
      act(button("Remove", { class: "quiet", "aria-label": "Remove the rule: " + ruleWords(r) }),
        () => api("DELETE", "/v1/rules/" + enc(r.id)))))));
}

// The answer to a workflow's ask step: a button for each choice, or a box to
// write in. What is typed is kept across redraws.
const typedAnswers = new Map();
export function answerBox(path, step) {
  const send = (value) => () => api("POST", path + "/answer", { step: step.id, answer: value });
  if (step.options && step.options.length) {
    return el("div", { class: "actions" }, step.options.map((o) => decision(button(o, { class: "primary" }), send(o))));
  }
  const key = path + "/" + step.id + "/" + step.position;
  const box = area(3, "Your answer");
  box.setAttribute("aria-label", "Your answer");
  box.value = typedAnswers.get(key) || "";
  box.addEventListener("input", () => typedAnswers.set(key, box.value));
  const go = act(button("Send answer", { class: "primary" }), async () => {
    if (!box.value.trim()) throw new Error("Write an answer first.");
    await send(box.value)();
    typedAnswers.delete(key);
  });
  return el("div", { class: "answer" }, box, el("div", { class: "actions" }, go));
}
