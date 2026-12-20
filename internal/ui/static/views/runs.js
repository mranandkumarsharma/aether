// The History screen: every run of an agent, wherever it came from, and the
// page of a run started on its own.

import { button, el } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { allEvents, api, enc } from "../core/api.js";
import { act, decision, detail, draw, folding, refresh, route } from "../core/page.js";
import { ago, finished, modelName, pill, stateOf, subject, toolWords } from "../parts/words.js";
import { agentNames, agents, avatar, realRuns } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";
import { applyFilter, filterTabs, nothingMatches } from "../parts/filter.js";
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

// History has a tab for each kind of record: chats, workflow runs, and runs
// started on their own. Each tab searches only its own kind.
const TABS = [["chats", "Chats"], ["workflows", "Workflow runs"], ["direct", "Direct runs"]];
const searches = { chats: "", workflows: "", direct: "" };
// Whether the Chats tab shows the archived chats in place of the others.
let archived = false;

function archivedToggle() {
  const toggle = button("", { class: "tab" + (archived ? " on" : ""), "aria-pressed": String(archived), title: "Show the chats put away" });
  toggle.append(icon("archive", 14), " Archived");
  toggle.addEventListener("click", () => { archived = !archived; refresh(); });
  return el("div", { class: "tabs", role: "group", "aria-label": "Show" }, toggle);
}
let typing;

// The search box of a tab. What it finds comes from the daemon, which looks
// in every message of a chat, every step of a workflow run, or a run's task,
// answer, and agent.
function searchBox(tab, placeholder) {
  const box = el("input", { type: "search", class: "search", placeholder, "aria-label": placeholder, autocomplete: "off" });
  box.value = searches[tab];
  box.addEventListener("input", () => {
    clearTimeout(typing);
    typing = setTimeout(() => { searches[tab] = box.value.trim(); refresh(); }, 250);
  });
  return box;
}

function historyTabs(current, counts) {
  return el("nav", { class: "pagetabs", "aria-label": "Kinds of history" }, TABS.map(([key, words]) =>
    el("a", { class: "pagetab" + (key === current ? " on" : ""), href: key === "chats" ? "#runs" : "#runs/" + key,
      "aria-current": key === current ? "page" : false }, words, counts[key] != null && el("span", { class: "n" }, String(counts[key])))));
}

function chatsTable(chats) {
  return el("table", { class: "data" },
    el("thead", {}, el("tr", {}, el("th", {}, "Chat"), el("th", {}, "Agent"), el("th", {}, "Messages"), el("th", {}, "Last used"))),
    el("tbody", {}, chats.map((c) => {
      const who = agentNames.get(c.agent_id) || "removed agent";
      return el("tr", { class: "link", onclick: (e) => { if (!e.target.closest("a, button")) location.hash = "chat/" + c.id; } },
        el("td", { class: "wide" }, el("a", { class: "strong", href: "#chat/" + c.id }, c.title || "Untitled"),
          c.match && el("div", { class: "muted snippet" }, c.match)),
        el("td", {}, el("span", { class: "with-ico" }, avatar(who, true), who)),
        el("td", {}, String(c.turns || 0)),
        el("td", { title: new Date(c.updated_at).toLocaleString() }, ago(c.updated_at)));
    })));
}

function workflowRunsTable(runs) {
  return el("table", { class: "data" },
    el("thead", {}, el("tr", {}, el("th", {}, "Run"), el("th", {}, "Workflow"), el("th", {}, "Version"), el("th", {}, "Status"),
      el("th", {}, "Input"), el("th", {}, "Started"))),
    el("tbody", {}, runs.map((r) => el("tr", { class: "link", onclick: (e) => { if (!e.target.closest("a, button")) location.hash = "workflows/" + r.id; } },
      el("td", {}, el("a", { class: "mono", href: "#workflows/" + r.id, title: r.id }, r.id.slice(0, 12) + "…")),
      el("td", {}, el("a", { href: "#workflows/" + r.workflow_id }, r.name)),
      el("td", {}, r.version ? "v" + r.version : "–"),
      el("td", {}, pill(r.state)),
      el("td", { class: "clip", title: r.input }, r.input),
      el("td", { title: new Date(r.created_at).toLocaleString() }, ago(r.created_at))))));
}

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
  el("span", { class: "runid mono", title: x.id }, x.id.slice(0, 13) + "…"),
  el("span", { class: "agent" }, avatar(who, true), el("span", {}, who)),
  el("span", { class: "ver" }, "v" + x.agent_version),
  el("span", { class: "when" }, ago(x.created_at)),
  el("span", { class: "took" }, took(x)));
}

export async function showRuns(id) {
  const all = await agents();
  const tab = TABS.some(([key]) => key === id) ? id : id ? "" : "chats";
  if (!tab) return showRun(id, all);
  const q = (words) => (words ? "q=" + enc(words) + "&" : "");
  const [chats, flowRuns, direct] = await Promise.all([
    api("GET", "/v1/chats?" + q(searches.chats) + (archived ? "archived=true" : "")).then((r) => r.chats),
    api("GET", "/v1/workflow-runs?summary=true&limit=200&" + q(searches.workflows)).then((r) => r.runs),
    api("GET", "/v1/executions?summary=true&scope=direct&" + q(searches.direct)).then((r) => realRuns(r.executions)),
  ]);
  if (route().view !== "runs" || route().id !== id) return;
  const counts = { chats: chats.length, workflows: flowRuns.length, direct: direct.length };
  const searching = searches[tab];
  draw(detail, ["history", tab, searches[tab] || "", archived, chats.map((c) => [c.id, c.updated_at, c.match]),
    flowRuns.map((r) => [r.id, r.state]), direct.map((x) => [x.id, x.state, ago(x.created_at)])], () => el("div", { class: "page broad" },
    pageTitle("run", "clock", "History", [fact(chats.length, chats.length === 1 ? "chat" : "chats"),
      fact(flowRuns.length, flowRuns.length === 1 ? "workflow run" : "workflow runs"),
      fact(direct.filter((x) => ["WAITING_FOR_APPROVAL", "RECOVERY_REQUIRED"].includes(x.state)).length, "need you")],
      el("a", { class: "button primary", href: "#chat" }, icon("ask", 14), "New chat")),
    historyTabs(tab, searching ? { [tab]: counts[tab] } : counts),
    tab === "chats" ? el("section", { class: "card flush history" },
      el("div", { class: "cardhead" }, searchBox("chats", "Search chats"),
        el("span", { class: "muted" }, searches.chats ? chats.length + (chats.length === 1 ? " chat has" : " chats have") + " it" : "Searches every message"),
        el("span", { class: "grow" }), archivedToggle()),
      chats.length ? chatsTable(chats) : el("p", { class: "muted pad" }, searches.chats ? "No chat has that."
        : archived ? "No archived chats." : ["No chats yet. ", el("a", { href: "#chat" }, "Start one"), "."]))
      : tab === "workflows" ? el("section", { class: "card flush history" },
        el("div", { class: "cardhead" }, searchBox("workflows", "Search workflow runs"),
          el("span", { class: "muted" }, "Searches inputs, workflow names, and what each step said")),
        flowRuns.length ? workflowRunsTable(flowRuns) : el("p", { class: "muted pad" }, searches.workflows ? "No workflow run has that." : "No workflow runs yet."))
        : el("section", { class: "card flush history" },
          el("div", { class: "cardhead" }, searchBox("direct", "Search direct runs"),
            el("span", { class: "muted" }, "Runs started on their own; searches tasks, answers, and agents"),
            el("span", { class: "grow" }), direct.length > 0 && filterTabs("runs", () => detail.querySelector(".runtable"), { box: false })),
          direct.length
            ? el("div", { class: "runtable" },
              el("div", { class: "runhead", "aria-hidden": "true" },
                el("span", {}, "Status"), el("span", {}, "Task"), el("span", {}, "Run ID"), el("span", {}, "Agent"),
                el("span", {}, "Version"), el("span", {}, "Started"), el("span", {}, "Took")),
              direct.map(runRow), nothingMatches())
            : el("p", { class: "muted pad" }, searches.direct ? "No direct run has that." : "No runs on their own yet.")),
    tab === "direct" && direct.length > 0 && cleanupCard()));
  if (tab === "direct") applyFilter("runs");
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
