// The audit log: sign-ins, changes to accounts and access, approvals, and
// every tool call an agent made. For admins only.

import { button, el, empty, field } from "../core/dom.js";
import { api, isAdmin } from "../core/api.js";
import { act, detail, draw, refresh } from "../core/page.js";
import { ago } from "../parts/words.js";
import { pageTitle } from "../parts/activity.js";

const WORDS = {
  signed_in: ["Signed in", "ok"], sign_in_failed: ["Sign-in failed", "bad"],
  sign_in_limited: ["Sign-in refused: too many tries", "bad"], signed_out: ["Signed out", ""],
  password_changed: ["Password changed", ""], account_added: ["Account added", ""],
  account_changed: ["Account changed", "wait"], account_removed: ["Account removed", "wait"],
  grants_changed: ["Access changed", "wait"], approved: ["Approved", "ok"], denied: ["Denied", "bad"],
  rule_made: ["Rule made", "wait"], rule_removed: ["Rule removed", "wait"],
  tool_ran: ["Tool ran", ""], tool_failed: ["Tool failed", "wait"], tool_refused: ["Tool refused", "bad"],
  answered: ["Answered", "ok"], workflow_changed: ["Workflow changed by an admin", "wait"], workflow_removed: ["Workflow removed by an admin", "bad"],
};
const words = (action) => WORDS[action] || [action, ""];

// What you chose to see, and the older pages you asked for, kept across redraws.
const filter = { action: "", account: "" };
let older = [];
let cursor = 0;
let check = null;

function startOver() {
  older = [];
  cursor = 0;
  refresh();
}

function query(before) {
  const q = new URLSearchParams({ limit: "100" });
  if (filter.action) q.set("action", filter.action);
  if (filter.account && isAdmin()) q.set("account", filter.account);
  if (before) q.set("before", String(before));
  return "/v1/audit?" + q;
}

function filters(actions) {
  const kind = el("select", { "aria-label": "Kind of entry" }, el("option", { value: "" }, "Everything"),
    actions.map((a) => el("option", { value: a }, words(a)[0])));
  kind.value = filter.action;
  kind.addEventListener("change", () => { filter.action = kind.value; startOver(); });
  const account = el("input", { type: "text", "aria-label": "Account", placeholder: "every account", autocomplete: "off", autocapitalize: "none" });
  account.value = filter.account;
  account.addEventListener("change", () => { filter.account = account.value.trim().toLowerCase(); startOver(); });
  return el("div", { class: "auditfilters" }, field("Show", kind), isAdmin() && field("Account", account));
}

function row(e) {
  const [what, tone] = words(e.action);
  const when = new Date(e.at);
  return el("tr", {},
    el("td", { title: when.toLocaleString() }, ago(e.at)),
    isAdmin() && el("td", {}, e.account || "–"),
    el("td", {}, e.actor || "unknown"),
    el("td", {}, el("span", { class: "pill " + tone }, what)),
    el("td", { class: "wrap" }, e.detail || ""),
    el("td", { class: "muted" }, e.from || ""));
}

function table(events) {
  return el("table", { class: "audit" },
    el("thead", {}, el("tr", {}, el("th", {}, "When"), isAdmin() && el("th", {}, "Account"), el("th", {}, "Who"),
      el("th", {}, "What"), el("th", {}, "Details"), el("th", {}, "From"))),
    el("tbody", {}, events.map(row)));
}

function verdict(c) {
  return c.intact
    ? el("p", { class: "notice ok" }, "The chain is intact: " + c.checked + " entries checked, none changed or removed.")
    : el("p", { class: "notice error" }, "The chain is broken at entry " + c.broken + ": it, or the entry before it, was changed or removed after it was written.");
}

export async function showAudit() {
  if (!isAdmin()) {
    draw(detail, ["audit", "admins"], () => el("div", { class: "page" },
      empty("For admins only", "The audit log shows what every account did. Ask an admin.")));
    return;
  }
  const page = await api("GET", query());
  // The newest page is read afresh each time; older pages stay as loaded.
  const seen = new Set(page.events.map((e) => e.id));
  const events = [...page.events, ...older.filter((e) => !seen.has(e.id))];
  const next = older.length ? cursor : page.before || 0;
  const more = next && act(button("Show older"), async () => {
    const got = await api("GET", query(next));
    older = [...older, ...got.events];
    cursor = got.before || 0;
    refresh();
  });
  const verify = isAdmin() && act(button("Check the chain"), async () => {
    check = await api("GET", "/v1/audit/verify");
    refresh();
  });
  draw(detail, ["audit", events, filter, check, next], () => el("div", { class: "page" },
    pageTitle("agent", "clock", "Audit log", ["Every account", "Kept for 180 days"], verify),
    check && verdict(check),
    filters(page.actions),
    events.length
      ? el("section", { class: "card auditcard" }, table(events))
      : empty("Nothing here yet", "Sign-ins, changes to accounts and access, approvals, and tool calls appear here."),
    more && el("div", { class: "actions" }, more)));
}
