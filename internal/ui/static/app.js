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
import { showChat, showChatList } from "./views/chat.js";
import { showInbox } from "./views/inbox.js";
import { updateNav } from "./views/nav.js";
import { installPalette } from "./views/palette.js";

const views = {
  home: showHome, runs: showRuns, agents: showAgents, workflows: showWorkflows, connections: showConnections,
  account: showAccount, users: showUsers, audit: showAudit, chat: showChat, inbox: showInbox,
};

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
  // The workflow builder fills the pane, with no page padding.
  const building = current === "workflows" && (id === "new" || route().sub === "edit");
  detail.classList.toggle("building", building);
  // A chat fills the pane: the conversation scrolls, the message box stays.
  detail.classList.toggle("chatting", current === "chat");
  for (const link of document.querySelectorAll("#nav > a")) link.classList.toggle("on", link.hash === "#" + current && !link.classList.contains("newchat"));
  document.querySelector("#nav .newchat").classList.toggle("on", current === "chat" && !id);
  document.getElementById("connections-link").hidden = !isAdmin();
  document.getElementById("users-link").hidden = !isAdmin();
  document.getElementById("audit-link").hidden = !isAdmin();
  document.getElementById("admin-head").hidden = !isAdmin();
  document.getElementById("who").textContent = userName();
  updateNav();
  // The screen reports a daemon that cannot be reached; the list need not.
  showChatList(current === "chat" ? id : "").catch(() => {});
  await views[current](id);
}

document.getElementById("signout").addEventListener("click", async () => {
  await signOut();
  forget(detail);
  location.hash = "home";
  refresh();
});

installPalette();
signIn().then(() => start(showCurrent));
