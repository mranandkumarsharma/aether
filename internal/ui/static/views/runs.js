// The Runs screen.

import { area, button, el, empty, field, heading } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { allEvents, api, enc } from "../core/api.js";
import { act, decision, detail, draw, folding, list } from "../core/page.js";
import { ago, dot, finished, modelName, pill, stateOf, subject, toolWords } from "../parts/words.js";
import { agentNames, agents, picked, realRuns } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";

let composer;

function newRun(all) {
  if (!composer) {
    const select = el("select", { "aria-label": "Agent" });
    const input = area(4, "What should your agent do?");
    const start = button("Start run", { class: "primary" });
    act(start, async () => {
      if (!input.value.trim()) throw new Error("Write what the agent should do first.");
      const run = await api("POST", "/v1/agents/" + enc(select.value) + "/executions", { input: input.value });
      input.value = "";
      location.hash = "runs/" + run.id;
    });
    input.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) start.click();
    });
    const node = el("div", { class: "card" }, field("Agent", select), field("Task", input),
      el("div", { class: "actions" }, start, el("span", { class: "muted" }, "⌘ + Enter to start")));
    composer = { node, select, signature: "" };
  }
  const signature = all.map((a) => a.id).join();
  if (composer.signature !== signature) {
    composer.signature = signature;
    composer.select.replaceChildren(...all.map((a) => el("option", { value: a.id }, a.name + "  —  " + modelName(a.model))));
  }
  if (picked.agent && all.some((a) => a.id === picked.agent)) {
    composer.select.value = picked.agent;
    picked.agent = "";
  }
  return composer.node;
}

export async function showRuns(id) {
  const all = await agents();
  const executions = await realRuns((await api("GET", "/v1/executions")).executions);
  draw(list, executions.map((x) => [x.id, x.state, ago(x.created_at)]), () => [
    el("a", { class: "button primary wideb", href: "#runs" }, "+ New run"),
    executions.length ? el("div", { class: "listhead" }, "History") : null,
    ...executions.map((x) =>
      el("a", { class: "item" + (x.id === id ? " on" : ""), href: "#runs/" + x.id },
        el("div", { class: "title" }, x.input),
        el("div", { class: "meta" }, dot(x.state), (agentNames.get(x.agent_id) || "removed") + " · " + ago(x.created_at)))),
  ]);

  if (id) return showRun(id);
  draw(detail, ["new", all.map((a) => a.id)], () => el("div", { class: "page" },
    heading("New run"),
    all.length
      ? newRun(all)
      : empty("No agents yet", "An agent decides what it may do. Create one to begin.",
          el("a", { class: "button primary", href: "#agents/new" }, "Create an agent"))));
}

function toolRow(call) {
  const body = call.error || call.output || "";
  return folding(call.id, { class: "tool" },
    [el("span", { class: "dot " + stateOf(call.state)[1] }), el("span", { class: "what" }, toolWords(call.name)),
      el("span", { class: "on-what" }, subject(call.arguments)),
      call.state !== "SUCCEEDED" && pill(call.state)],
    el("pre", {}, "Request: " + call.arguments + (body ? "\n\n" + body.slice(0, 4000) : "")));
}

async function showRun(id) {
  const path = "/v1/executions/" + enc(id);
  const [run, calls, approvals, events] = await Promise.all([
    api("GET", path),
    api("GET", path + "/tool-invocations").then((r) => r.tool_invocations),
    api("GET", path + "/approvals").then((r) => r.approvals),
    allEvents(path),
  ]);
  draw(detail, [run, calls, approvals, events.length], () => el("div", { class: "page" },
    el("div", { class: "pagehead" },
      el("h1", {}, agentNames.get(run.agent_id) || "Run"), pill(run.state), el("span", { class: "grow" }),
      !finished(run.state) && act(button("Cancel", { class: "danger" }), () => api("POST", path + "/cancel"))),
    el("div", { class: "you" }, run.input),
    calls.length ? el("div", { class: "activity" }, calls.map(toolRow)) : null,
    approvals.filter((a) => a.state === "PENDING").map(approvalCard),
    calls.filter((c) => c.state === "UNKNOWN").map((c) => {
      const resolve = (outcome) => () => api("POST", "/v1/tool-invocations/" + enc(c.id) + "/reconcile", { outcome });
      return el("div", { class: "card attention" },
        el("h2", {}, "Did this happen? " + toolWords(c.name)),
        el("p", {}, c.error || "The outcome is unknown. Check before answering."),
        c.observation && el("p", {}, c.observation),
        el("pre", {}, c.arguments),
        el("div", { class: "actions" },
          decision(button("It happened"), resolve("succeeded")),
          decision(button("It did not"), resolve("failed"))));
    }),
    run.output && el("div", { class: "card" }, markdown(run.output)),
    run.error && el("div", { class: "card" }, el("h2", {}, "It did not finish"), el("pre", {}, run.error)),
    folding(run.id + "-events", { class: "more" }, "Technical details",
      el("div", { class: "muted" }, run.id + " · " + new Date(run.created_at).toLocaleString()),
      el("table", { class: "events" }, events.map((e) => el("tr", {},
        el("td", {}, String(e.sequence)), el("td", {}, new Date(e.created_at).toLocaleTimeString()), el("td", {}, e.type)))))));
}
