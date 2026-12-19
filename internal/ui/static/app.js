// The web page: signs in, then shows the screen named in the address.

import { isAdmin, isSignedIn, signIn } from "./core/api.js";
import { app, forget, list, route, start } from "./core/page.js";
import { showHome } from "./views/home.js";
import { showRuns } from "./views/runs.js";
import { showAgents } from "./views/agents.js";
import { showWorkflows } from "./views/workflows.js";
import { showConnections } from "./views/connections.js";
import { updateNav } from "./views/nav.js";

const views = { home: showHome, runs: showRuns, agents: showAgents, workflows: showWorkflows, connections: showConnections };
const WIDE = ["home", "runs", "agents", "connections"];

async function showCurrent() {
  const { view, id } = route();
  const current = views[view] ? view : "home";
  // The workflow builder needs the whole width: its list of workflows is one
  // click away, behind "Workflows".
  const building = current === "workflows" && id !== "" && !id.startsWith("run_");
  app.classList.toggle("wide", WIDE.includes(current) || building);
  // A screen without the list column leaves it empty, so that nothing stale
  // stays in the page out of sight.
  if (WIDE.includes(current) && list.childElementCount) {
    list.replaceChildren();
    forget(list);
  }
  document.getElementById("detail").classList.toggle("building", building);
  for (const link of document.querySelectorAll("#nav a")) link.classList.toggle("on", link.hash === "#" + current);
  if (!isSignedIn()) throw new Error("Not signed in. Run ./scripts/start.sh in a terminal.");
  document.getElementById("connections-link").hidden = !isAdmin();
  updateNav();
  await views[current](id);
}

signIn().then(() => start(showCurrent));
