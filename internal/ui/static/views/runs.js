// The History screen: every run of an agent, wherever it came from, and the
// page of a run started on its own.

import { button, el } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { allEvents, api, enc } from "../core/api.js";
import { act, decision, detail, draw, folding, refresh, route } from "../core/page.js";
import { ago, finished, modelName, pill, stateOf, subject, toolWords } from "../parts/words.js";
import { agentNames, agents, avatar, realRuns } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";
import { applyFilter, filterTabs, hadFocus, nothingMatches } from "../parts/filter.js";
import { cleanupCard } from "../parts/cleanup.js";
import { icon } from "../parts/icons.js";
import { compact, duration, fact, idWithCopy, pageTitle, sideCard, tickElapsed, tookOrGoing } from "../parts/activity.js";

// Where a run came from: a chat, a workflow run, or on its own. A run that is
// part of a chat or a workflow is looked at there, where it makes sense.
const FROM = {
  chat: { icon: "ask", words: "Chat", href: (src) => "#chat/" + src.id },
  workflow: { icon: "workflow", words: "Workflow", href: (src) => "#workflows/" + src.id },
};
const fromOf = (x) => (x.source && FROM[x.source.kind]) || null;
const hrefOf = (x) => (fromOf(x) ? fromOf(x).href(x.source) : "#runs/" + x.id);

function fromCell(x) {
  const f = fromOf(x);
  if (!f) return el("span", { class: "from direct", title: "Started on its own, from the API or the command line" }, icon("runs", 12), "Direct");
  return el("span", { class: "from src-" + x.source.kind, title: f.words + ": " + x.source.name }, icon(f.icon, 12), el("span", {}, x.source.name || f.words));
}

// Which runs are shown, by where they came from.
let showing = "all";
const SOURCES = [["all", "Everything"], ["chat", "Chats"], ["workflow", "Workflows"], ["direct", "Direct"]];
const kindOf = (x) => (x.source ? x.source.kind : "direct");

// How long a run took, or that it is still going.
function took(x) {
  if (!finished(x.state)) return "going";
  return duration(new Date(x.updated_at) - new Date(x.started_at || x.created_at));
}

function runRow(x) {
  const who = agentNames.get(x.agent_id) || "removed";
  return el("a", {
    class: "item runrow", href: hrefOf(x),
    "data-state": x.state, "data-text": (x.input + " " + who + " " + x.state + " " + (x.source ? x.source.name : "direct")).toLowerCase(),
  },
  el("span", { class: "status" }, pill(x.state)),
  el("span", { class: "task" }, x.input),
  fromCell(x),
  el("span", { class: "runid mono", title: x.id }, x.id.slice(0, 13) + "…"),
  el("span", { class: "agent" }, avatar(who, true), el("span", {}, who)),
  el("span", { class: "ver" }, "v" + x.agent_version),
  el("span", { class: "when" }, ago(x.created_at)),
  el("span", { class: "took" }, took(x)));
}

export async function showRuns(id) {
  const all = await agents();
  const executions = await realRuns((await api("GET", "/v1/executions?summary=true")).executions);
  if (id) return showRun(id, all);

  const cursor = hadFocus("runs");
  const count = (kind) => (kind === "all" ? executions.length : executions.filter((x) => kindOf(x) === kind).length);
  const shown = showing === "all" ? executions : executions.filter((x) => kindOf(x) === showing);
  const sourceTabs = el("div", { class: "tabs", role: "group", "aria-label": "Where runs came from" }, SOURCES.map(([key, words]) =>
    button([words, el("span", { class: "n" }, String(count(key)))], {
      class: "tab" + (showing === key ? " on" : ""), "aria-pressed": String(showing === key),
      onclick: () => { showing = key; refresh(); },
    })));
  draw(detail, ["runs", showing, all.map((a) => a.id), executions.map((x) => [x.id, x.state, ago(x.created_at), x.source && x.source.id])], () => el("div", { class: "page broad" },
    pageTitle("run", "clock", "History", [fact(executions.length, executions.length === 1 ? "run listed" : "runs listed"),
      fact(executions.filter((x) => ["WAITING_FOR_APPROVAL", "RECOVERY_REQUIRED"].includes(x.state)).length, "need you"),
      fact(executions.filter((x) => !finished(x.state)).length, "not finished")],
      el("a", { class: "button primary", href: "#chat" }, icon("ask", 14), "New chat")),
    el("p", { class: "muted lead" }, "Every time an agent worked: in a chat, in a workflow, or on its own. A run that was part of a chat or a workflow opens there."),
    el("section", { class: "card flush history" },
      el("div", { class: "cardhead" }, sourceTabs, el("span", { class: "grow" }),
        executions.length > 0 && filterTabs("runs", () => detail.querySelector(".runtable"))),
      shown.length
        ? el("div", { class: "runtable" },
          el("div", { class: "runhead", "aria-hidden": "true" },
            el("span", {}, "Status"), el("span", {}, "Task"), el("span", {}, "From"), el("span", {}, "Run ID"), el("span", {}, "Agent"),
            el("span", {}, "Version"), el("span", {}, "Started"), el("span", {}, "Took")),
          shown.map(runRow), nothingMatches())
        : el("p", { class: "muted pad" }, executions.length ? "None of these yet."
          : all.length ? ["No runs yet. ", el("a", { href: "#chat" }, "Start a chat"), " or run a workflow."]
            : ["No agents yet. ", el("a", { href: "#agents/new" }, "Create one"), " to begin."])),
    executions.length > 0 && cleanupCard()));
  applyFilter("runs", cursor);
}

function toolRow(call) {
  const body = call.error || call.output || "";
  return folding(call.id, { class: "tool" },
    [el("span", { class: "dot " + stateOf(call.state)[1] }), el("span", { class: "what" }, toolWords(call.name)),
      el("span", { class: "on-what" }, subject(call.arguments)),
      call.state !== "SUCCEEDED" && pill(call.state)],
    el("pre", {}, "Request: " + call.arguments + (body ? "\n\n" + body.slice(0, 4000) : "")));
}

// What has been read of recent runs. A finished run cannot change, so it is
// read once; for the others only new events are asked for.
const read = new Map();

async function readRun(id) {
  const known = read.get(id);
  if (known && finished(known.run.state)) return known;
  const path = "/v1/executions/" + enc(id);
  // The state is read first: if it says finished, what follows is complete.
  const run = await api("GET", path);
  const events = known ? known.events : [];
  const [calls, approvals, more] = await Promise.all([
    api("GET", path + "/tool-invocations").then((r) => r.tool_invocations),
    api("GET", path + "/approvals").then((r) => r.approvals),
    allEvents(path, events.length ? events[events.length - 1].sequence : 0),
  ]);
  const latest = { run, calls, approvals, events: events.concat(more) };
  if (read.size >= 20) read.clear();
  read.set(id, latest);
  return latest;
}

// tokensUsed adds up what the model reported for each of its answers.
function tokensUsed(events) {
  let input = 0, output = 0;
  for (const e of events) {
    if (e.type === "model.responded" && e.payload.usage) {
      input += e.payload.usage.input_tokens;
      output += e.payload.usage.output_tokens;
    }
  }
  return input || output ? compact(input) + " in · " + compact(output) + " out" : "";
}

const BUSY = ["QUEUED", "RUNNING", "WAITING_FOR_MODEL", "WAITING_FOR_TOOL"];
const answerCard = (text) => el("div", { class: "card answer" }, el("div", { class: "cardlabel" }, icon("agent", 13), "Answer"), markdown(text));

// The answer being written, and the run being followed to get it.
let partial = { id: "", text: "" };
let following = "";

// follow shows an answer as it arrives, while its run is at work and on screen.
async function follow(id) {
  if (following === id) return;
  following = id;
  let state = "";
  try {
    while (route().view === "runs" && route().id === id && !document.hidden) {
      const latest = await api("GET", "/v1/executions/" + enc(id) + "/partial");
      if (latest.text && following === id) {
        partial = { id, text: latest.text };
        const box = document.getElementById("partial");
        if (box) box.replaceChildren(answerCard(latest.text));
      }
      // Something else happened, such as a tool call: redraw the whole run.
      if (state && latest.state !== state) refresh();
      state = latest.state;
      if (!BUSY.includes(state)) break;
      await new Promise((resolve) => setTimeout(resolve, 250));
    }
  } catch {
    // The next refresh reports a daemon that cannot be reached.
  }
  if (following === id) following = "";
}

async function showRun(id, all) {
  const path = "/v1/executions/" + enc(id);
  const { run, calls, approvals, events } = await readRun(id);
  if (partial.id !== id || run.state !== "WAITING_FOR_MODEL") partial = { id, text: "" };
  const agent = all.find((a) => a.id === run.agent_id);
  draw(detail, [run, calls, approvals, events.length], () => el("div", { class: "page broad" },
    el("a", { class: "backlink", href: "#runs" }, icon("back", 14), "History"),
    el("div", { class: "pagehead" },
      el("h1", {}, agentNames.get(run.agent_id) || "Run"), pill(run.state), el("span", { class: "grow" }),
      !finished(run.state) && act(button("Cancel", { class: "danger" }), () => api("POST", path + "/cancel"))),
    fromOf(run) && el("div", { class: "card belongs" }, icon(fromOf(run).icon, 16),
      el("span", {}, "This run is part of " + (run.source.kind === "chat" ? "the chat " : "a run of the workflow "), el("strong", {}, run.source.name), "."),
      el("span", { class: "grow" }),
      el("a", { class: "button", href: hrefOf(run) }, run.source.kind === "chat" ? "Open the chat" : "Open the workflow run")),
    el("div", { class: "runlayout" }, el("div", { class: "main" },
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
    BUSY.includes(run.state) && el("div", { id: "partial" }, partial.text ? answerCard(partial.text) : null),
    run.output && answerCard(run.output),
    run.error && el("div", { class: "card" }, el("h2", {}, "It did not finish"), el("pre", {}, run.error)),
    folding(run.id + "-events", { class: "more" }, "Technical details",
      el("div", { class: "muted" }, run.id + " · " + new Date(run.created_at).toLocaleString()),
      el("table", { class: "events" }, events.map((e) => el("tr", {},
        el("td", {}, String(e.sequence)), el("td", {}, new Date(e.created_at).toLocaleTimeString()), el("td", {}, e.type)))))),
    sideCard("Details", [
      ["Status", pill(run.state)],
      ["Agent", el("a", { href: "#agents/" + run.agent_id }, agentNames.get(run.agent_id) || "removed")],
      ["Model", agent ? modelName(agent.model) : null],
      ["Version", run.agent_version ? String(run.agent_version) : null],
      ["Started", new Date(run.created_at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })],
      [finished(run.state) ? "Took" : "Going for", tookOrGoing(run.started_at || run.created_at, run.updated_at, finished(run.state))],
      ["Tokens", tokensUsed(events) || "–"],
      ["Tool calls", String(calls.length)],
      ["Run", idWithCopy(run.id)],
    ]))));
  tickElapsed(detail);
  if (BUSY.includes(run.state)) follow(id);
}
