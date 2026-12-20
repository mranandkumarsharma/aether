// The Runs screen.

import { area, button, el, field } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { allEvents, api, enc } from "../core/api.js";
import { act, decision, detail, draw, folding, refresh, route } from "../core/page.js";
import { ago, finished, modelName, pill, stateOf, subject, toolWords } from "../parts/words.js";
import { agentNames, agents, avatar, picked, realRuns } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";
import { applyFilter, filterTabs, hadFocus, nothingMatches } from "../parts/filter.js";
import { cleanupCard } from "../parts/cleanup.js";
import { icon } from "../parts/icons.js";
import { compact, duration, fact, idWithCopy, pageTitle, sideCard, tickElapsed, tookOrGoing } from "../parts/activity.js";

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
    const node = el("section", { class: "card composer" },
      el("div", { class: "cardhead" }, el("h2", {}, "New run"), el("span", { class: "muted" }, "⌘ + Enter to start")),
      el("div", { class: "composerrow" }, field("Agent", select), field("Task", input)),
      el("div", { class: "actions" }, start, el("span", { class: "muted" }, "It asks you before it changes anything.")));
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

// How long a run took, or that it is still going.
function took(x) {
  if (!finished(x.state)) return "going";
  return duration(new Date(x.updated_at) - new Date(x.started_at || x.created_at));
}

function runRow(x) {
  const who = agentNames.get(x.agent_id) || "removed";
  return el("a", {
    class: "item runrow", href: "#runs/" + x.id,
    "data-state": x.state, "data-text": (x.input + " " + who + " " + x.state).toLowerCase(),
  },
  el("span", { class: "status" }, pill(x.state)),
  el("span", { class: "task" }, x.input),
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
  draw(detail, ["runs", all.map((a) => a.id), executions.map((x) => [x.id, x.state, ago(x.created_at)])], () => el("div", { class: "page broad" },
    pageTitle("run", "runs", "Runs", [fact(executions.length, executions.length === 1 ? "run listed" : "runs listed"),
      fact(executions.filter((x) => ["WAITING_FOR_APPROVAL", "RECOVERY_REQUIRED"].includes(x.state)).length, "need you"),
      fact(executions.filter((x) => !finished(x.state)).length, "not finished")]),
    all.length
      ? newRun(all)
      : el("div", { class: "empty" }, el("div", { class: "art" }, icon("agent", 26)),
          el("h2", {}, "No agents yet"), el("p", {}, "An agent decides what it may do. Create one to begin."),
          el("div", { class: "actions" }, el("a", { class: "button primary", href: "#agents/new" }, "Create an agent"))),
    all.length > 0 && el("section", { class: "card flush history" },
      el("div", { class: "cardhead" }, el("h2", {}, "History"),
        executions.length > 0 && filterTabs("runs", () => detail.querySelector(".runtable"))),
      executions.length
        ? el("div", { class: "runtable" },
          el("div", { class: "runhead", "aria-hidden": "true" },
            el("span", {}, "Status"), el("span", {}, "Task"), el("span", {}, "Run ID"), el("span", {}, "Agent"), el("span", {}, "Version"),
            el("span", {}, "Started"), el("span", {}, "Took")),
          executions.map(runRow), nothingMatches())
        : el("p", { class: "muted pad" }, "No runs yet. Write a task above and start one.")),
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
    el("a", { class: "backlink", href: "#runs" }, icon("back", 14), "All runs"),
    el("div", { class: "pagehead" },
      el("h1", {}, agentNames.get(run.agent_id) || "Run"), pill(run.state), el("span", { class: "grow" }),
      !finished(run.state) && act(button("Cancel", { class: "danger" }), () => api("POST", path + "/cancel"))),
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
