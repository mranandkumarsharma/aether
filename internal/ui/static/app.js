// The web page: signs in, then shows the screen named in the address.

import { isAdmin, isSignedIn, signIn, signOut, userName } from "./core/api.js";
import { app, detail, forget, list, refresh, route, start } from "./core/page.js";
import { showHome } from "./views/home.js";
import { showRuns } from "./views/runs.js";
import { showAgents } from "./views/agents.js";
import { showWorkflows } from "./views/workflows.js";
import { showConnections } from "./views/connections.js";
import { showLogin } from "./views/login.js";
import { showAccount, showUsers } from "./views/users.js";
import { showAudit } from "./views/audit.js";
import { showChat } from "./views/chat.js";
import { updateNav } from "./views/nav.js";

const views = {
  home: showHome, runs: showRuns, agents: showAgents, workflows: showWorkflows, connections: showConnections,
  account: showAccount, users: showUsers, audit: showAudit, chat: showChat,
};
const WIDE = ["home", "runs", "agents", "workflows", "connections", "account", "users", "audit"];

async function showCurrent() {
  // With no session, the sign-in screen is all there is.
  const signedIn = isSignedIn();
  app.classList.toggle("signedout", !signedIn);
  if (!signedIn) {
    list.replaceChildren();
    forget(list);
    return showLogin();
  }
  const { view, id } = route();
  const current = views[view] ? view : "home";
  // The workflow builder needs the whole width: its list of workflows is one
  // click away, behind "Workflows".
  const building = current === "workflows" && (id === "new" || route().sub === "edit");
  app.classList.toggle("wide", WIDE.includes(current) || building);
  // A screen without the list column leaves it empty, so that nothing stale
  // stays in the page out of sight.
  if (WIDE.includes(current) && list.childElementCount) {
    list.replaceChildren();
    forget(list);
  }
  detail.classList.toggle("building", building);
  // A chat fills the pane: the conversation scrolls, the message box stays.
  detail.classList.toggle("chatting", current === "chat");
  for (const link of document.querySelectorAll("#nav a")) link.classList.toggle("on", link.hash === "#" + current);
  document.getElementById("connections-link").hidden = !isAdmin();
  document.getElementById("users-link").hidden = !isAdmin();
  document.getElementById("audit-link").hidden = !isAdmin();
  document.getElementById("who").textContent = userName();
  updateNav();
  await views[current](id);
}

document.getElementById("signout").addEventListener("click", async () => {
  await signOut();
  forget(detail);
  location.hash = "home";
  refresh();
});

signIn().then(() => start(showCurrent));
