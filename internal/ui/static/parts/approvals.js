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

export function approvalCard(approval) {
  const decide = (value) => () => api("POST", "/v1/approvals/" + enc(approval.id) + "/decision", { decision: value });
  return el("div", { class: "card attention" },
    el("h2", {}, "Allow this? " + toolWords(approval.tool_name)),
    changeView(approval.summary),
    el("div", { class: "actions" },
      decision(button("Approve", { class: "primary" }), decide("approve")),
      decision(button("Deny"), decide("deny"))));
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
