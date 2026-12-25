// The Home screen: ask an agent at once, see what waits for you, what happened
// lately, and what comes next.

import { el } from "../core/dom.js";
import { api, enc, userName } from "../core/api.js";
import { detail, draw } from "../core/page.js";
import { ago, modelName, pill, runState } from "../parts/words.js";
import { agentNames, agents, realRuns } from "../parts/agents.js";
import { icon } from "../parts/icons.js";
import { compact, share } from "../parts/activity.js";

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

function row(href, kind, iconName, title, who, state, at) {
  return el("a", { class: "row", href },
    el("span", { class: "tint " + kind }, icon(iconName, 14)),
    el("span", { class: "what" }, el("span", { class: "title" }, title || "Untitled"), el("span", { class: "who" }, who)),
    state ? pill(state) : el("span"), el("span", { class: "when" }, ago(at)));
}

function greeting() {
  const h = new Date().getHours();
  return h < 5 ? "Good evening" : h < 12 ? "Good morning" : h < 18 ? "Good afternoon" : "Good evening";
}

// The box on Home: write, and a chat with the chosen agent begins.
let homeAgent = "";
const homeBox = { node: null };
function askBox(all) {
  if (!all.some((a) => a.id === homeAgent)) homeAgent = all[0].id;
  if (!homeBox.node) {
    const input = el("textarea", { rows: 1, placeholder: "Ask an agent to do something…", "aria-label": "Ask an agent" });
    const pick = el("select", { "aria-label": "Agent to ask", title: "Agent to ask" });
    pick.addEventListener("change", () => { homeAgent = pick.value; });
    const go = el("button", { type: "button", class: "primary send", "aria-label": "Start the chat", title: "Start the chat (Enter)" }, icon("up", 16));
    go.addEventListener("click", async () => {
      const text = input.value.trim();
      if (!text) return input.focus();
      go.disabled = true;
      try {
        const made = await api("POST", "/v1/chats", { agent_id: pick.value, message: text });
        input.value = "";
        location.hash = "chat/" + made.chat.id;
      } finally {
        go.disabled = false;
      }
    });
    input.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
        event.preventDefault();
        go.click();
      }
    });
    input.addEventListener("input", () => {
      input.style.height = "";
      input.style.height = Math.min(input.scrollHeight, 180) + "px";
    });
    homeBox.node = el("div", { class: "chatfield homeask" }, input, el("div", { class: "chatbar" }, el("div", { class: "chatslot" }, pick), go));
    homeBox.pick = pick;
  }
  // The agents may have changed since the box was made.
  homeBox.pick.replaceChildren(...all.map((a) => el("option", { value: a.id }, a.name + " · " + modelName(a.model))));
  homeBox.pick.value = homeAgent;
  return homeBox.node;
}

const stat = (label, value, note) => el("div", { class: "stat" }, el("div", { class: "label" }, label), el("div", { class: "value" }, value), el("div", { class: "muted" }, note));

export async function showHome() {
  const all = await agents();
  const [stats, { executions }, { runs }, { workflows }, { chats }] = await Promise.all([
    api("GET", "/v1/stats"), api("GET", "/v1/executions?summary=true&scope=direct"),
    api("GET", "/v1/workflow-runs?summary=true"), api("GET", "/v1/workflows"), api("GET", "/v1/chats")]);
  const mine = await realRuns(executions);
  const upcoming = await comingUp(workflows);

  const today = stats.days[stats.days.length - 1];
  const runsOn = (d) => d.runs.done + d.runs.failed + d.runs.other + d.workflow_runs.done + d.workflow_runs.failed + d.workflow_runs.other;
  // Getting started: shown until each first step is done.
  const steps = [
    ["Create an agent", true, "#agents/new"],
    ["Chat with it", stats.agents.length > 0, "#chat"],
    ["Build a workflow", workflows.length > 0, "#workflows/new"],
    ["Let a trigger start one", workflows.some((w) => w.triggers.some((t) => t.enabled)), "#workflows"],
  ];
  const stepsDone = steps.filter((s) => s[1]).length;
  const week = stats.days.slice(-7);
  const sum = (list, pick) => list.reduce((n, d) => n + pick(d), 0);
  const weekDone = sum(week, (d) => d.runs.done + d.workflow_runs.done);
  const weekFailed = sum(week, (d) => d.runs.failed + d.workflow_runs.failed);
  const recent = [
    ...chats.map((c) => ({ href: "#chat/" + c.id, kind: "agent", ico: "ask", title: c.title, who: "Chat with " + (agentNames.get(c.agent_id) || "a removed agent"), at: c.updated_at })),
    ...mine.map((x) => ({ href: "#runs/" + x.id, kind: "agent", ico: "agent", title: x.input, who: agentNames.get(x.agent_id) || "removed", state: x.state, at: x.created_at })),
    ...runs.map((r) => ({ href: "#workflows/" + r.id, kind: "workflow", ico: "workflow", title: r.name, who: r.input ? "Input: " + r.input : "Workflow run", state: runState(r), at: r.created_at })),
  ].sort((a, b) => new Date(b.at) - new Date(a.at)).slice(0, 7);
  const name = userName();

  draw(detail, ["home", stats, recent.map((r) => [r.href, r.state, ago(r.at)]), upcoming.map((u) => [u.w.id, u.t.id, String(u.at)]),
    all.map((a) => a.id + a.model), Math.floor(Date.now() / 60000)], () => {
    if (!all.length) {
      return el("div", { class: "page" }, el("div", { class: "empty" }, el("div", { class: "art" }, icon("agent", 26)),
        el("h2", {}, "No agents yet"), el("p", {}, "An agent decides what it may do. Create one to begin."),
        el("div", { class: "actions" }, el("a", { class: "button primary", href: "#agents/new" }, "Create an agent"))));
    }
    return el("div", { class: "page" },
      el("div", { class: "homehello" },
        el("h1", {}, greeting() + (name && name !== "owner" ? ", " + name : "")),
        el("p", { class: "muted" }, new Date().toLocaleDateString(undefined, { weekday: "long", day: "numeric", month: "long" }),
          stats.active ? " · " + stats.active + " at work now" : "")),
      askBox(all),
      stats.waiting > 0 && el("a", { class: "homeneeds", href: "#inbox" }, icon("approval", 18),
        el("span", {}, el("b", {}, String(stats.waiting)), stats.waiting === 1 ? " thing waits for you" : " things wait for you"),
        el("span", { class: "grow" }), "Open Needs you →"),
      el("div", { class: "homegrid" },
        el("div", { class: "col" },
          el("section", { class: "card flush" }, el("div", { class: "cardhead" }, el("h2", {}, "Recent"), el("a", { href: "#runs" }, "All history")),
            recent.length ? el("div", { class: "rows" }, recent.map((r) => row(r.href, r.kind, r.ico, r.title, r.who, r.state, r.at)))
              : el("p", { class: "muted pad" }, "Nothing yet. Ask an agent above."))),
        el("div", { class: "col" },
          stepsDone < steps.length && el("section", { class: "card flush" },
            el("div", { class: "cardhead" }, el("h2", {}, "Get started"), el("span", { class: "muted" }, stepsDone + " of " + steps.length + " done")),
            el("ul", { class: "checklist" }, steps.map(([what, done, href]) => el("li", { class: done ? "done" : "" },
              el("span", { class: "mark" }, icon("check", 13)), el("span", { class: "what" }, what),
              !done && el("a", { href }, "Start"))))),
          el("section", { class: "card homestats" },
            el("div", { class: "cardhead" }, el("h2", {}, "Today")),
            el("div", { class: "stats" },
              stat("Runs today", String(runsOn(today)), "begun"),
              stat("Succeeded", share(weekDone, weekFailed), "last 7 days"),
              stat("Tokens", compact(today.tokens), "today"))),
          upcoming.length > 0 && el("section", { class: "card flush" }, el("div", { class: "cardhead" }, el("h2", {}, "Coming up")),
            el("div", { class: "rows" }, upcoming.map(({ w, t, at }) =>
              el("a", { class: "row", href: "#workflows/" + w.id },
                el("span", { class: "tint workflow" }, icon(t.type === "timer" ? "clock" : t.type, 14)),
                el("span", { class: "what" }, el("span", { class: "title" }, w.name),
                  el("span", { class: "who" }, t.type === "timer" ? "Timer " + t.id : t.type === "webhook" ? "Takes webhook calls" : "Watches " + ((t.folder || "").split("/").filter(Boolean).pop() || "a folder"))),
                el("span", { class: "when" }, at ? when(at) : "listening"))))))));
  });
}
