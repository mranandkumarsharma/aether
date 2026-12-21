// Needs you: everything that waits for you, in one place, oldest first. An
// approval is answered right here; a question or a check opens where it is.

import { api, enc } from "../core/api.js";
import { el, empty } from "../core/dom.js";
import { detail, draw } from "../core/page.js";
import { waiting } from "../parts/waiting.js";
import { approvalCard } from "../parts/approvals.js";
import { fact, pageTitle } from "../parts/activity.js";
import { agentNames } from "../parts/agents.js";
import { ago } from "../parts/words.js";
import { icon } from "../parts/icons.js";

function item(kind, where, title, at, href, open, ...body) {
  return el("section", { class: "card inboxitem" },
    el("div", { class: "inboxhead" },
      el("span", { class: "tint " + (kind === "chat" ? "agent" : kind), "aria-hidden": "true" }, icon(kind === "workflow" ? "workflow" : kind === "chat" ? "ask" : "agent", 16)),
      el("div", { class: "words" }, el("div", { class: "where" }, where, " · ", ago(at)), el("div", { class: "title" }, title || "No input")),
      el("a", { class: "button", href }, open)),
    ...body);
}

export async function showInbox() {
  const { executions, runs } = await waiting();
  const pending = await Promise.all(executions.map((x) => x.state === "WAITING_FOR_APPROVAL"
    ? api("GET", "/v1/executions/" + enc(x.id) + "/approvals").then((r) => r.approvals.filter((a) => a.state === "PENDING"))
    : []));
  const n = executions.length + runs.length;
  const items = [
    ...executions.map((x, i) => {
      const chat = x.source && x.source.kind === "chat";
      const who = agentNames.get(x.agent_id) || "an agent";
      return { at: x.created_at, node: item(chat ? "chat" : "agent", chat ? "Chat with " + who : "Run of " + who, x.input, x.created_at,
        chat ? "#chat/" + x.source.id : "#runs/" + x.id, chat ? "Open the chat" : "Open the run",
        ...pending[i].map(approvalCard),
        x.state === "RECOVERY_REQUIRED" && el("p", { class: "muted" }, "A tool's outcome is unknown: open the run to check what happened.")) };
    }),
    ...runs.map((r) => ({ at: r.created_at, node: item("workflow", "Workflow " + r.name, r.input, r.created_at, "#workflows/" + r.id, "Open the run",
      el("p", { class: "muted" }, r.state === "RECOVERY_REQUIRED" ? "A step's outcome is unknown: open the run to check it." : "It waits for your approval or your answer.")) })),
  ].sort((a, b) => (a.at < b.at ? -1 : 1));
  const signature = ["inbox", executions.map((x) => [x.id, x.state]), runs.map((r) => [r.id, r.state]), pending.map((p) => p.map((a) => a.id))];
  draw(detail, signature, () => el("div", { class: "page" },
    pageTitle("run", "approval", "Needs you", [n ? fact(n, n === 1 ? "thing waits for you" : "things wait for you") : "All clear"]),
    n === 0
      ? empty("Nothing needs you", "When an agent asks before it acts, or a workflow asks you something, it waits here.")
      : el("div", { class: "inbox" }, items.map((i) => i.node))));
}
