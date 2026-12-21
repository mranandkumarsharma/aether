// The count beside "Needs you" in the sidebar, and in the tab's title: how many runs wait for you, for
// an approval, an answer, or a check. Read at each redraw.

import { waiting } from "../parts/waiting.js";

export async function updateNav() {
  try {
    const { executions, runs, asked } = await waiting();
    const n = executions.length + runs.length + asked.length;
    const count = document.querySelector('#nav a[href="#inbox"] .count');
    count.hidden = n === 0;
    count.textContent = String(n);
    count.setAttribute("aria-label", n === 1 ? "1 needs you" : n + " need you");
    count.title = count.getAttribute("aria-label");
    // The tab says it too, so that a page in the background shows it.
    document.title = n ? "(" + n + ") Aether" : "Aether";
  } catch {
    // The screen itself reports a daemon that cannot be reached.
  }
}
