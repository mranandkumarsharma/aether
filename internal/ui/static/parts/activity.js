// Pictures of activity: tiles with a number, a strip of a run's latest
// outcomes, and runs per day as bars. Everything is drawn from elements, with
// the numbers also given as text for screen readers.

import { el } from "../core/dom.js";
import { icon } from "./icons.js";
import { stateOf } from "./words.js";

// compact writes a large number briefly, such as 12.3k.
export function compact(n) {
  if (n < 1000) return String(n);
  if (n < 1e6) return (n / 1000).toFixed(n < 1e4 ? 1 : 0).replace(/\.0$/, "") + "k";
  return (n / 1e6).toFixed(1).replace(/\.0$/, "") + "M";
}

// share is done out of finished, as a whole percent, or a dash if none finished.
export const share = (done, failed) => (done + failed ? Math.round((100 * done) / (done + failed)) + "%" : "–");

// duration writes a length of time briefly, such as 2 min 5 s.
export function duration(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return s + " s";
  const m = Math.floor(s / 60);
  if (m < 60) return m + " min" + (s % 60 ? " " + (s % 60) + " s" : "");
  const h = Math.floor(m / 60);
  return h + " h" + (m % 60 ? " " + (m % 60) + " min" : "");
}

// tile is one number with its name and a note.
export const tile = (label, value, note, tone = "", extra = null) =>
  el("div", { class: "tile " + tone }, el("div", { class: "label" }, label), el("div", { class: "value" }, value),
    note && el("div", { class: "note" }, note), extra);

// delta says how a number moved since the day before.
export function delta(now, before) {
  if (now === before) return el("span", { class: "delta" }, "same as yesterday");
  const up = now > before;
  return el("span", { class: "delta " + (up ? "up" : "down") }, (up ? "▲ " : "▼ ") + Math.abs(now - before) + " vs yesterday");
}

// strip shows the latest outcomes, oldest first, as small squares.
export function strip(states, total = 10) {
  const shown = states.slice(-total);
  return el("span", { class: "strip", role: "img", "aria-label": "Latest runs: " + shown.map((s) => stateOf(s)[0]).join(", ") },
    Array.from({ length: total - shown.length }, () => el("span", { class: "cell none" })),
    shown.map((s) => el("span", { class: "cell " + (stateOf(s)[1] || "plain"), title: stateOf(s)[0] })));
}

const day = (date) => new Date(date + "T12:00:00");
const dayName = (date) => day(date).toLocaleDateString(undefined, { weekday: "short", day: "numeric", month: "short" });

// dayChart shows runs and workflow runs begun each day, by how they ended.
export function dayChart(days) {
  const totals = days.map((d) => ({
    date: d.date,
    done: d.runs.done + d.workflow_runs.done,
    failed: d.runs.failed + d.workflow_runs.failed,
    other: d.runs.other + d.workflow_runs.other,
  }));
  const most = Math.max(1, ...totals.map((t) => t.done + t.failed + t.other));
  const words = (t) => dayName(t.date) + ": " + t.done + " done, " + t.failed + " failed, " + t.other + " other";
  return el("div", { class: "daychart" },
    el("div", { class: "legend" },
      el("span", {}, el("i", { class: "done" }), "Done"), el("span", {}, el("i", { class: "failed" }), "Failed"),
      el("span", {}, el("i", { class: "other" }), "Other")),
    el("div", { class: "plot", role: "img", "aria-label": "Runs begun each day, last " + days.length + " days" },
      el("div", { class: "scale" }, el("span", {}, String(most)), el("span", {}, "0")),
      el("div", { class: "bars" }, totals.map((t, i) => {
        // Heights are set through the style object, which the page's rules
        // allow; a style written into the markup they do not.
        const bar = (kind, n) => {
          if (!n) return null;
          const node = el("span", { class: kind });
          node.style.height = (100 * n) / most + "%";
          return node;
        };
        return el("div", { class: "day" + (i === totals.length - 1 ? " today" : ""), title: words(t) },
          el("div", { class: "stack" }, bar("other", t.other), bar("failed", t.failed), bar("done", t.done)),
          el("span", { class: "tick" }, i === totals.length - 1 ? "Today" : i % 2 === 1 ? "" : day(t.date).toLocaleDateString(undefined, { day: "numeric", month: "short" })));
      }))),
    el("table", { class: "sr-only" }, el("tr", {}, el("th", {}, "Day"), el("th", {}, "Done"), el("th", {}, "Failed"), el("th", {}, "Other")),
      totals.map((t) => el("tr", {}, el("td", {}, dayName(t.date)), el("td", {}, String(t.done)), el("td", {}, String(t.failed)), el("td", {}, String(t.other))))));
}

// sideCard lists facts about one thing, beside its page. Each fact is a label
// and a value, which may be text or an element; facts with no value are left out.
export function sideCard(title, facts) {
  return el("aside", { class: "sidecard", "aria-label": title }, el("h2", {}, title),
    el("dl", {}, facts.filter(([, value]) => value != null && value !== "" && value !== false).map(([label, value]) =>
      el("div", { class: "fact" }, el("dt", {}, label), el("dd", {}, value)))));
}

// idWithCopy shows an id briefly, with a button that copies all of it.
export function idWithCopy(id) {
  const copy = el("button", { type: "button", class: "copy quiet", title: "Copy " + id }, "Copy");
  copy.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(id);
      copy.textContent = "Copied";
    } catch {
      copy.textContent = "Select it";
    }
  });
  return el("span", {}, el("code", { title: id }, id.length > 14 ? id.slice(0, 12) + "…" : id), copy);
}

// tookOrGoing says how long a run took, or has been going. A run still going
// keeps counting: tickElapsed updates the words without redrawing the page,
// which would replace buttons under the pointer.
export function tookOrGoing(start, end, finishedNow) {
  if (finishedNow) return duration(new Date(end) - new Date(start));
  return el("span", { class: "elapsed", "data-since": start }, duration(Date.now() - new Date(start)) + " so far");
}

export function tickElapsed(root) {
  for (const node of root.querySelectorAll(".elapsed[data-since]")) {
    node.textContent = duration(Date.now() - new Date(node.dataset.since)) + " so far";
  }
}

// The page redraws only when something changes, so a run's time counts here,
// with no request.
setInterval(() => { if (!document.hidden) tickElapsed(document); }, 1000);

// pageTitle is a screen's heading: an icon in its kind's colour, the title, a
// line of facts, and the screen's own buttons.
export function pageTitle(kind, iconName, title, facts, ...actions) {
  return el("div", { class: "pagehead pagetitle" },
    el("span", { class: "tint " + kind, "aria-hidden": "true" }, icon(iconName, 22)),
    el("div", { class: "words" }, el("h1", {}, title),
      facts && facts.length > 0 && el("div", { class: "sub" }, facts.map((f) => el("span", {}, f)))),
    actions.length > 0 && el("div", { class: "acts" }, actions));
}

// fact writes a number in bold before its words, for a page title.
export const fact = (n, words) => [el("b", {}, String(n)), " " + words];

// spark draws a trend as small bars, the last one the latest.
export function spark(values) {
  const most = Math.max(1, ...values);
  return el("div", { class: "spark", "aria-hidden": "true" }, values.map((v) => {
    const bar = el("span", { class: v ? "" : "zero" });
    bar.style.height = Math.max(8, (100 * v) / most) + "%";
    return bar;
  }));
}

