// The Home screen: what Aether has done lately, what waits for you, and what
// comes next, at a glance.

import { el } from "../core/dom.js";
import { api, enc } from "../core/api.js";
import { detail, draw } from "../core/page.js";
import { ago, pill } from "../parts/words.js";
import { agentNames, agents, realRuns } from "../parts/agents.js";
import { icon } from "../parts/icons.js";
import { compact, dayChart, delta, fact, pageTitle, share, spark, strip, tile } from "../parts/activity.js";

const NEEDS = ["WAITING_FOR_APPROVAL", "RECOVERY_REQUIRED"];

// The next times each saved timer fires, and the triggers that listen.
async function comingUp(workflows) {
  const out = [];
  for (const w of workflows) {
    const on = w.triggers.filter((t) => t.enabled);
    if (on.some((t) => t.type === "timer")) {
      for (const t of (await api("GET", "/v1/workflows/" + enc(w.id) + "/timers")).timers) {
        if (t.type === "timer" && t.enabled && t.next_at) out.push({ w, t, at: new Date(t.next_at) });
      }
    }
    for (const t of on.filter((t) => t.type !== "timer")) out.push({ w, t, at: null });
  }
  return out.sort((a, b) => (a.at && b.at ? a.at - b.at : a.at ? -1 : b.at ? 1 : 0)).slice(0, 6);
}

const when = (at) => {
  const minutes = Math.round((at - Date.now()) / 60000);
  if (minutes < 1) return "now";
  if (minutes < 60) return "in " + minutes + " min";
  if (minutes < 24 * 60) return "in " + Math.round(minutes / 60) + " h";
  return at.toLocaleString(undefined, { weekday: "short", hour: "2-digit", minute: "2-digit" });
};

function row(href, kind, title, who, state, at) {
  return el("a", { class: "row", href },
    el("span", { class: "tint " + kind }, icon(kind, 14)),
    el("span", { class: "what" }, el("span", { class: "title" }, title), el("span", { class: "who" }, who)),
    pill(state), el("span", { class: "when" }, ago(at)));
}

export async function showHome() {
  const all = await agents();
  const [stats, { executions }, { runs }, { workflows }] = await Promise.all([
    api("GET", "/v1/stats"), api("GET", "/v1/executions?summary=true"),
    api("GET", "/v1/workflow-runs?summary=true"), api("GET", "/v1/workflows")]);
  const mine = await realRuns(executions);
  const upcoming = await comingUp(workflows);

  const today = stats.days[stats.days.length - 1];
  const yesterday = stats.days[stats.days.length - 2];
  const runsOn = (d) => d.runs.done + d.runs.failed + d.runs.other + d.workflow_runs.done + d.workflow_runs.failed + d.workflow_runs.other;
  // Getting started: shown until each first step is done.
  const steps = [
    ["Create an agent", true, "#agents/new"],
    ["Give it a task", stats.agents.length > 0, "#runs"],
    ["Build a workflow", workflows.length > 0, "#workflows/new"],
    ["Let a trigger start one", workflows.some((w) => w.triggers.some((t) => t.enabled)), "#workflows"],
  ];
  const stepsDone = steps.filter((s) => s[1]).length;
  const week = stats.days.slice(-7);
  const sum = (list, pick) => list.reduce((n, d) => n + pick(d), 0);
  const weekDone = sum(week, (d) => d.runs.done + d.workflow_runs.done);
  const weekFailed = sum(week, (d) => d.runs.failed + d.workflow_runs.failed);
  const waiting = [
    ...mine.filter((x) => NEEDS.includes(x.state)).map((x) => ({ href: "#runs/" + x.id, kind: "agent", title: x.input,
      who: agentNames.get(x.agent_id) || "removed", state: x.state, at: x.created_at })),
    ...runs.filter((r) => NEEDS.includes(r.state)).map((r) => ({ href: "#workflows/" + r.id, kind: "workflow", title: r.input,
      who: r.name, state: r.state, at: r.created_at })),
  ];
  const recent = [
    ...mine.map((x) => ({ href: "#runs/" + x.id, kind: "agent", title: x.input, who: agentNames.get(x.agent_id) || "removed", state: x.state, at: x.created_at })),
    ...runs.map((r) => ({ href: "#workflows/" + r.id, kind: "workflow", title: r.input, who: r.name, state: r.state, at: r.created_at })),
  ].sort((a, b) => new Date(b.at) - new Date(a.at)).slice(0, 8);
  const busiest = stats.agents.filter((a) => all.some((x) => x.id === a.agent_id)).slice(0, 5);
  const dateLine = new Date().toLocaleDateString(undefined, { weekday: "long", day: "numeric", month: "long" });

  draw(detail, ["home", stats, mine.map((x) => [x.id, x.state]), runs.map((r) => [r.id, r.state]),
    upcoming.map((u) => [u.w.id, u.t.id, String(u.at)]), all.map((a) => a.id), Math.floor(Date.now() / 60000)], () => {
    if (!all.length) {
      return el("div", { class: "page" }, el("div", { class: "empty" }, el("div", { class: "art" }, icon("agent", 26)),
        el("h2", {}, "No agents yet"), el("p", {}, "An agent decides what it may do. Create one to begin."),
        el("div", { class: "actions" }, el("a", { class: "button primary", href: "#agents/new" }, "Create an agent"))));
    }
    return el("div", { class: "page broad" },
      pageTitle("home", "home", "Home", [dateLine, fact(stats.active, "at work now"), fact(stats.waiting, "waiting for you")],
        el("a", { class: "button", href: "#workflows/new" }, "Build a workflow"),
        el("a", { class: "button primary", href: "#runs" }, icon("plus", 15), "New run")),
      el("div", { class: "tiles" },
        tile("Runs today", String(runsOn(today)), delta(runsOn(today), runsOn(yesterday)), "", spark(stats.days.map(runsOn))),
        tile("Succeeded, 7 days", share(weekDone, weekFailed), weekDone + weekFailed ? weekDone + " of " + (weekDone + weekFailed) + " finished" : "Nothing finished yet",
          "", spark(stats.days.map((d) => d.runs.done + d.workflow_runs.done))),
        tile("Waiting for you", String(stats.waiting), stats.waiting ? "Approvals and answers" : "Nothing to do", stats.waiting ? "wait" : ""),
        tile("Tokens today", compact(today.tokens), compact(sum(week, (d) => d.tokens)) + " in 7 days", "", spark(stats.days.map((d) => d.tokens)))),
      el("div", { class: "homegrid" },
        el("div", { class: "col" },
          el("section", { class: "card" }, el("div", { class: "cardhead" }, el("h2", {}, "Activity"),
            el("span", { class: "muted" }, "Runs and workflow runs begun each day")), dayChart(stats.days)),
          el("section", { class: "card flush" }, el("div", { class: "cardhead" }, el("h2", {}, "Recent runs"),
            el("a", { href: "#runs" }, "All runs")),
          recent.length ? el("div", { class: "rows" }, recent.map((r) => row(r.href, r.kind, r.title, r.who, r.state, r.at)))
            : el("p", { class: "muted pad" }, "No runs yet. Start one from Runs."))),
        el("div", { class: "col" },
          stepsDone < steps.length && el("section", { class: "card flush" },
            el("div", { class: "cardhead" }, el("h2", {}, "Get started"), el("span", { class: "muted" }, stepsDone + " of " + steps.length + " done")),
            el("div", { class: "progress" }, (() => { const bar = el("span"); bar.style.width = (100 * stepsDone) / steps.length + "%"; return bar; })()),
            el("ul", { class: "checklist" }, steps.map(([what, done, href]) => el("li", { class: done ? "done" : "" },
              el("span", { class: "mark" }, icon("check", 13)), el("span", { class: "what" }, what),
              !done && el("a", { href }, "Start"))))),
          el("section", { class: "card flush" + (waiting.length ? " attention" : "") },
            el("div", { class: "cardhead" }, el("h2", {}, "Needs you"), waiting.length > 0 && el("span", { class: "count" }, String(waiting.length))),
            waiting.length ? el("div", { class: "rows" }, waiting.slice(0, 6).map((r) => row(r.href, r.kind, r.title, r.who, r.state, r.at)))
              : el("p", { class: "muted pad" }, "Nothing is waiting for you.")),
          el("section", { class: "card flush" }, el("div", { class: "cardhead" }, el("h2", {}, "Coming up")),
            upcoming.length ? el("div", { class: "rows" }, upcoming.map(({ w, t, at }) =>
              el("a", { class: "row", href: "#workflows/" + w.id },
                el("span", { class: "tint workflow" }, icon(t.type === "timer" ? "clock" : t.type, 14)),
                el("span", { class: "what" }, el("span", { class: "title" }, w.name),
                  el("span", { class: "who" }, t.type === "timer" ? "Timer " + t.id : t.type === "webhook" ? "Takes webhook calls" : "Watches " + ((t.folder || "").split("/").filter(Boolean).pop() || "a folder"))),
                el("span", { class: "when" }, at ? when(at) : "listening"))))
              : el("p", { class: "muted pad" }, "No timers or triggers are switched on.")),
          el("section", { class: "card flush" }, el("div", { class: "cardhead" }, el("h2", {}, "Busiest agents"), el("a", { href: "#agents" }, "All agents")),
            busiest.length ? el("div", { class: "rows" }, busiest.map((a) =>
              el("a", { class: "row", href: "#agents/" + a.agent_id },
                el("span", { class: "tint agent" }, icon("agent", 14)),
                el("span", { class: "what" }, el("span", { class: "title" }, agentNames.get(a.agent_id) || "removed"),
                  el("span", { class: "who" }, a.runs + (a.runs === 1 ? " run" : " runs") + " · " + share(a.done, a.failed) + " done")),
                strip(a.recent))))
              : el("p", { class: "muted pad" }, "No runs in the last 30 days.")))));
  });
}
