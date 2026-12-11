// Asking the user to allow a change, shared by runs and workflows.

import { button, el } from "../core/dom.js";
import { api, enc } from "../core/api.js";
import { decision } from "../core/page.js";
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
