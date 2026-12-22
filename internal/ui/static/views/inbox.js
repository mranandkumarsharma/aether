// Needs you: everything that waits for you, in one place, oldest first. An
// approval is answered right here; a question or a check opens where it is.

import { api, enc } from "../core/api.js";
import { button, el, empty } from "../core/dom.js";
import { decision, detail, draw } from "../core/page.js";
import { waiting } from "../parts/waiting.js";
import { answerBox, approvalCard, rulesList } from "../parts/approvals.js";
import { fact, pageTitle } from "../parts/activity.js";
import { agentNames } from "../parts/agents.js";
import { ago } from "../parts/words.js";
import { icon } from "../parts/icons.js";

function item(kind, where, title, at, href, open, ...body) {
  return el("section", { class: "card inboxitem" },
    el("div", { class: "inboxhead" },
      el("span", { class: "tint " + (kind === "chat" ? "agent" : kind), "aria-hidden": "true" }, icon(kind === "workflow" ? "workflow" : kind === "chat" ? "ask" : "agent", 16)),
      el("div", { class: "words" }, el("div", { class: "where" }, where, " · ", ago(at)), el("div", { class: "title" }, title || "No input")),
      href && el("a", { class: "button", href }, open)),
    ...body);
}

// A workflow's own approval and ask steps, answered here as on the run's page.
function waitingSteps(run) {
  const path = "/v1/workflow-runs/" + enc(run.id);
  return run.steps.filter((s) => s.state === "WAITING_FOR_APPROVAL" && ["ask", "approval", "wait_url"].includes(s.type)).map((step) =>
    el("div", { class: "card attention" },
      el("h2", {}, step.type === "ask" ? "It asks you" : step.type === "wait_url" ? "Allow this watch?" : "Allow it to go on?"),
      step.prompt && el("pre", {}, step.prompt),
      step.type === "ask" ? answerBox(path, step) : el("div", { class: "actions" },
        decision(button("Approve", { class: "primary" }), () => api("POST", path + "/decision", { step: step.id, decision: "approve" })),
        decision(button("Deny"), () => api("POST", path + "/decision", { step: step.id, decision: "deny" })))));
}

// A question another account's run asks you: only the question, answered here.
function askedOf(q) {
  const path = "/v1/asked/" + enc(q.account) + "/workflow-runs/" + enc(q.run_id);
  const step = { id: q.step, options: q.options, position: 0 };
  const whom = q.approver ? "you" : "an admin";
  return item("workflow", (q.account === "owner" ? "The owner" : q.account) + " asks " + whom + " · Workflow " + q.workflow,
    q.type === "ask" ? "A question" : "An approval", q.since, "", "",
    el("div", { class: "card attention" },
      el("h2", {}, q.type === "ask" ? "It asks you" : "Allow it to go on?"),
      q.prompt && el("pre", {}, q.prompt),
      q.type === "ask" ? answerBox(path, step) : el("div", { class: "actions" },
        decision(button("Approve", { class: "primary" }), () => api("POST", path + "/decision", { step: q.step, decision: "approve" })),
        decision(button("Deny"), () => api("POST", path + "/decision", { step: q.step, decision: "deny" })))));
}

export async function showInbox() {
  const { executions, runs, asked } = await waiting();
  const pending = await Promise.all(executions.map((x) => x.state === "WAITING_FOR_APPROVAL"
    ? api("GET", "/v1/executions/" + enc(x.id) + "/approvals").then((r) => r.approvals.filter((a) => a.state === "PENDING"))
    : []));
  // A waiting workflow run is read whole, to answer its question or approval here.
  const detailOf = (await Promise.all(runs.map((r) => api("GET", "/v1/workflow-runs/" + enc(r.id)))))
    .map((run) => ({ ...run, steps: run.steps || [] }));
  const stepPending = await Promise.all(detailOf.map(async (run) => {
    const lists = await Promise.all(run.steps.filter((s) => s.execution_state === "WAITING_FOR_APPROVAL").map((s) =>
      api("GET", "/v1/executions/" + enc(s.execution_id) + "/approvals").then((x) => x.approvals.filter((a) => a.state === "PENDING"))));
    return lists.flat();
  }));
  const n = executions.length + runs.length + asked.length;
  const rules = await api("GET", "/v1/rules").then((r) => r.rules).catch(() => []);
  const items = [
    ...executions.map((x, i) => {
      const from = x.source ? x.source.kind : "";
      const who = agentNames.get(x.agent_id) || "an agent";
      const [kind, where, href, open] = from === "chat" ? ["chat", "Chat with " + who, "#chat/" + x.source.id, "Open the chat"]
        : from === "workflow" ? ["workflow", "Workflow " + x.source.name, "#workflows/" + x.source.id, "Open the run"]
          : ["agent", "Run of " + who, "#runs/" + x.id, "Open the run"];
      return { at: x.created_at, node: item(kind, where, x.input, x.created_at, href, open,
        ...pending[i].map(approvalCard),
        x.state === "RECOVERY_REQUIRED" && el("p", { class: "muted" }, "A tool's outcome is unknown: open the run to check what happened.")) };
    }),
    ...runs.map((r, i) => ({ at: r.created_at, node: item("workflow", "Workflow " + r.name, r.input, r.created_at, "#workflows/" + r.id, "Open the run",
      ...waitingSteps(detailOf[i]), ...stepPending[i].map(approvalCard),
      r.state === "RECOVERY_REQUIRED" && el("p", { class: "muted" }, "A step's outcome is unknown: open the run to check it.")) })),
    ...asked.map((q) => ({ at: q.since, node: askedOf(q) })),
  ].sort((a, b) => (a.at < b.at ? -1 : 1));
  const signature = ["inbox", executions.map((x) => [x.id, x.state]), runs.map((r) => [r.id, r.state]), pending.map((p) => p.map((a) => a.id)),
    detailOf.map((run) => run.steps.map((s) => [s.id, s.state, s.execution_state])), stepPending.map((p) => p.map((a) => a.id)),
    asked.map((q) => [q.account, q.run_id, q.step]), rules.map((r) => [r.id, r.uses, r.until])];
  draw(detail, signature, () => el("div", { class: "page" },
    pageTitle("run", "approval", "Needs you", [n ? fact(n, n === 1 ? "thing waits for you" : "things wait for you") : "All clear"]),
    n === 0
      ? empty("Nothing needs you", "When an agent asks before it acts, or a workflow asks you something, it waits here.")
      : el("div", { class: "inbox" }, items.map((i) => i.node)),
    rulesList(rules)));
}
