// The History screen: every run of an agent, wherever it came from, and the
// page of a run started on its own.

import { button, el } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { allEvents, api, enc } from "../core/api.js";
import { act, decision, detail, draw, folding, refresh, route } from "../core/page.js";
import { ago, finished, modelName, pill, runState, stateOf, subject, toolWords } from "../parts/words.js";
import { agentNames, agents, realRuns } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";
import { applyFilter, filterTabs, nothingMatches } from "../parts/filter.js";
import { cleanupCard } from "../parts/cleanup.js";
import { icon } from "../parts/icons.js";
import { historySearch } from "../parts/search.js";
import { compact, duration, fact, idWithCopy, pageTitle, sideCard, tickElapsed, tookOrGoing } from "../parts/activity.js";
import { models } from "../parts/models.js";
import { download } from "../parts/portable.js";

// Where a run came from: a chat, a workflow run, or on its own. A run that is
// part of a chat or a workflow is looked at there, where it makes sense.
const FROM = {
  chat: { icon: "ask", words: "Chat", href: (src) => "#chat/" + src.id },
  workflow: { icon: "workflow", words: "Workflow", href: (src) => "#workflows/" + src.id },
};
const fromOf = (x) => (x.source && FROM[x.source.kind]) || null;
const hrefOf = (x) => (fromOf(x) ? fromOf(x).href(x.source) : "#runs/" + x.id);

// History is one timeline of everything that happened: chats, workflow runs,
// and runs started on their own, newest first and grouped by day. Chips narrow
// it to one kind; one search box asks the daemon, which looks in every message
// of a chat, every step of a workflow run, and a run's task, answer, and agent.
const KINDS = [["all", "All"], ["chats", "Chats"], ["workflows", "Workflow runs"], ["direct", "Single runs"]];
// How many of each kind are asked for; "Show more" asks for more.
const PAGE = 200;
let wanted = PAGE;
// Whether the chats shown are the archived ones in place of the others.
let archived = false;
let typing;

function searchBox() {
  const box = el("input", { type: "search", class: "search", placeholder: "Search chats, runs, answers…", "aria-label": "Search history", autocomplete: "off" });
  box.value = historySearch.text;
  box.addEventListener("input", () => {
    clearTimeout(typing);
    typing = setTimeout(() => { historySearch.text = box.value.trim(); wanted = PAGE; refresh(); }, 250);
  });
  return box;
}

function kindChips(current, counts) {
  return el("nav", { class: "kchips", "aria-label": "Kinds of history" }, KINDS.map(([key, words]) =>
    el("a", { class: "kchip" + (key === current ? " on" : ""), href: key === "all" ? "#runs" : "#runs/" + key,
      "aria-current": key === current ? "page" : false }, words, el("span", { class: "n" }, counts[key]))));
}

function archivedToggle() {
  const toggle = button("", { class: "kchip" + (archived ? " on" : ""), "aria-pressed": String(archived), title: "Show the chats put away" });
  toggle.append(icon("archive", 13), " Archived");
  toggle.addEventListener("click", () => { archived = !archived; refresh(); });
  return toggle;
}

// How long a run took, or that it is still going.
function took(x) {
  if (!finished(x.state)) return "going";
  return duration(new Date(x.updated_at) - new Date(x.started_at || x.created_at));
}

// One row of the timeline: what kind, what it was, who did it, how it went.
function row({ kind, href, title, sub, match, state, at, extra }) {
  const ico = { chat: "ask", workflow: "workflow", direct: "agent" }[kind];
  return el("a", { class: "item hrow", href, "data-kind": kind, "data-state": state || "CHAT",
    "data-text": (title + " " + sub + " " + (state || "")).toLowerCase() },
  el("span", { class: "tint " + (kind === "workflow" ? "workflow" : "agent"), "aria-hidden": "true" }, icon(ico, 15)),
  el("span", { class: "words" }, el("span", { class: "title" }, title || "Untitled"),
    el("span", { class: "sub" }, sub), match && el("span", { class: "muted snippet" }, match)),
  extra ? el("span", { class: "extra muted" }, extra) : el("span"),
  state ? pill(state) : el("span"),
  el("span", { class: "when", title: new Date(at).toLocaleString() }, ago(at)));
}

function dayOf(at) {
  const d = new Date(at), today = new Date();
  const days = Math.round((new Date(today.toDateString()) - new Date(d.toDateString())) / 86400000);
  return days === 0 ? "Today" : days === 1 ? "Yesterday" : d.toLocaleDateString(undefined, { weekday: days < 7 ? "long" : undefined, day: "numeric", month: "long" });
}

function timeline(items) {
  const out = [];
  let day = "";
  for (const item of items) {
    const d = dayOf(item.at);
    if (d !== day) out.push(el("div", { class: "dayhead" }, (day = d)));
    out.push(row(item));
  }
  return out;
}

export async function showRuns(id) {
  const all = await agents();
  const kind = KINDS.some(([key]) => key === id) ? id : id ? "" : "all";
  if (!kind) return showRun(id, all);
  const search = historySearch.text;
  const q = (search ? "q=" + enc(search) + "&" : "") + "limit=" + wanted + "&";
  const [chats, flowRuns, rawDirect] = await Promise.all([
    api("GET", "/v1/chats?" + q + (archived ? "archived=true" : "")).then((r) => r.chats),
    api("GET", "/v1/workflow-runs?summary=true&" + q).then((r) => r.runs),
    api("GET", "/v1/executions?summary=true&scope=direct&" + q).then((r) => r.executions),
  ]);
  const direct = await realRuns(rawDirect);
  // A kind that filled what was asked for may have more, older ones.
  const full = { chats: chats.length >= wanted, workflows: flowRuns.length >= wanted, direct: rawDirect.length >= wanted };
  if (route().view !== "runs" || route().id !== id) return;
  const n = { chats: chats.length, workflows: flowRuns.length, direct: direct.length };
  const counts = Object.fromEntries(Object.entries(n).map(([k, v]) => [k, v + (full[k] ? "+" : "")]));
  counts.all = n.chats + n.workflows + n.direct + (full.chats || full.workflows || full.direct ? "+" : "");
  const shownKinds = kind === "all" ? ["chats", "workflows", "direct"] : [kind];
  const more = shownKinds.some((k) => full[k]);
  const items = [
    ...(kind === "all" || kind === "chats" ? chats.map((c) => ({ kind: "chat", href: "#chat/" + c.id, title: c.title,
      sub: "Chat with " + (agentNames.get(c.agent_id) || "a removed agent") + " · " + (c.turns || 0) + ((c.turns || 0) === 1 ? " message" : " messages"),
      match: c.match, at: c.updated_at })) : []),
    ...(kind === "all" || kind === "workflows" ? flowRuns.map((r) => ({ kind: "workflow", href: "#workflows/" + r.id, title: r.name,
      sub: r.input ? "Input: " + r.input : "No input", state: runState(r), at: r.created_at, extra: r.version ? "v" + r.version : "" })) : []),
    ...(kind === "all" || kind === "direct" ? direct.map((x) => ({ kind: "direct", href: "#runs/" + x.id, title: x.input,
      sub: (agentNames.get(x.agent_id) || "removed agent") + (finished(x.state) ? " · took " + took(x) : " · still going"), state: x.state, at: x.created_at })) : []),
  ].sort((a, b) => (a.at < b.at ? 1 : -1))
    // Past the newest `wanted`, a kind that has more could leave a gap.
    .slice(0, more ? wanted : undefined);
  const none = search ? "Nothing in your history has that."
    : kind === "chats" && archived ? "No archived chats."
      : kind === "chats" ? "No chats yet." : kind === "workflows" ? "No workflow runs yet." : kind === "direct" ? "No runs on their own yet." : "Nothing has happened yet.";
  const waitingNow = [...flowRuns, ...direct].filter((x) => ["WAITING_FOR_APPROVAL", "RECOVERY_REQUIRED"].includes(runState(x))).length;
  draw(detail, ["history", kind, search, archived, wanted, more, items.map((i) => [i.href, i.state, i.match, ago(i.at)])], () => el("div", { class: "page" },
    pageTitle("run", "clock", "History", [fact(counts.all, counts.all === 1 ? "thing" : "things"), waitingNow ? fact(waitingNow, "need you") : null].filter(Boolean)),
    el("div", { class: "historybar" }, searchBox(), el("div", { class: "chiprow" }, kindChips(kind, counts),
      el("span", { class: "grow" }), kind === "chats" && archivedToggle(),
      kind === "direct" && direct.length > 0 && filterTabs("runs", () => detail.querySelector(".timeline"), { box: false }))),
    items.length
      ? el("section", { class: "card flush timeline runtable" }, timeline(items), nothingMatches(),
        more && el("div", { class: "showmore" }, button("Show older", { onclick: () => { wanted += PAGE; refresh(); } })))
      : el("p", { class: "muted pad nothing" }, none),
    kind === "direct" && direct.length > 0 && cleanupCard()));
  if (kind === "direct") applyFilter("runs");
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

// What replaying a run showed, by run, kept across redraws.
const replays = new Map();

// replayCard turns a finished run into a test case: replay it with its
// recorded answers and tool results, save it to check later with
// "aether case check", or try it with another model. Nothing is run again.
function replayCard(run, choices) {
  const path = "/v1/executions/" + enc(run.id);
  const result = replays.get(run.id);
  const pick = el("select", { "aria-label": "Try with model" }, el("option", { value: "" }, "Another model…"),
    choices.filter((m) => m.ready).map((m) => el("option", { value: m.id }, m.label)));
  const go = async (model) => {
    const c = await api("GET", path + "/case");
    const out = await api("POST", "/v1/replay", model ? { case: c, model } : { case: c });
    replays.set(run.id, { model, out });
  };
  return el("section", { class: "card replay" },
    el("h2", {}, "Test case"),
    el("p", { class: "muted" }, "Replays use what this run recorded: the model's answers and each tool's result. Nothing is read, changed or sent again."),
    el("div", { class: "actions" },
      act(button("Replay"), () => go("")),
      act(button("Save as test case"), async () => download("case-" + run.id + ".json", await api("GET", path + "/case"))),
      pick, act(button("Try"), () => { if (!pick.value) throw new Error("Choose a model to try."); return go(pick.value); })),
    result && el("div", { class: "replayout " + (result.model ? "" : result.out.same ? "ok" : "bad") },
      el("strong", {}, result.model ? "With " + result.model + ": ended " + result.out.result.state.toLowerCase()
        : result.out.same ? "Replays the same" : "Replays differently"),
      el("span", { class: "muted" }, " · " + result.out.answers + (result.out.answers === 1 ? " answer, " : " answers, ")
        + (result.out.calls || []).length + " tool calls, " + result.out.took),
      (result.out.differences || []).length > 0 && el("ul", {}, result.out.differences.map((d) => el("li", {}, d))),
      result.model && (result.out.calls || []).length > 0 && el("ul", {}, result.out.calls.map((c) => el("li", {}, toolWords(c.name) + ": " + c.state.toLowerCase()))),
      result.model && el("pre", {}, result.out.result.output || result.out.result.error)));
}

async function showRun(id, all) {
  const path = "/v1/executions/" + enc(id);
  const [{ run, calls, approvals, events }, choices] = await Promise.all([readRun(id), models().catch(() => [])]);
  if (partial.id !== id || run.state !== "WAITING_FOR_MODEL") partial = { id, text: "" };
  const agent = all.find((a) => a.id === run.agent_id);
  draw(detail, [run, calls, approvals, events.length, replays.get(id), choices.map((m) => [m.id, m.ready])], () => el("div", { class: "page broad" },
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
    finished(run.state) && replayCard(run, choices),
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
