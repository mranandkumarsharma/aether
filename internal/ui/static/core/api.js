// Talking to the daemon.

const KEY = "aether-session";

// One redraw reads each address once: the screen and the sidebar share what
// they ask for. Each reader gets its own copy. Writes, and waits for changes,
// are never shared.
let cycle = null;
export const beginCycle = () => { cycle = new Map(); };
export const endCycle = () => { cycle = null; };

async function send(method, path, body) {
  const headers = { Authorization: "Aether-Session " + sessionStorage.getItem(KEY) };
  if (body) headers["Content-Type"] = "application/json";
  const res = await fetch(path, { method, headers, body: body && JSON.stringify(body) });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401) {
    // The session ended: the page shows the sign-in screen at its next redraw.
    forgetSession();
    throw new Error("Your session ended. Sign in again.");
  }
  if (!res.ok) throw new Error(data.error ? data.error.message : "Request failed: " + res.status);
  return data;
}

export async function api(method, path, body) {
  const shared = cycle && method === "GET" && !path.startsWith("/v1/changes");
  if (!shared) return send(method, path, body);
  if (!cycle.has(path)) cycle.set(path, send(method, path, body));
  return structuredClone(await cycle.get(path));
}

export async function signIn() {
  const match = location.hash.match(/^#code=([0-9a-f]+)$/);
  if (!match) return;
  // The code works once; remove it from the address and history.
  history.replaceState(null, "", "#home");
  const res = await fetch("/v1/ui/sessions", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ code: match[1] }),
  });
  if (res.ok) keepSession(await res.json());
}

// Who this page has worked for, so that it never shows one person's work to
// another who signs in after them.
let worksFor = isSignedIn() ? userName() : "";

// keepSession says whether the session is someone else's than the last one.
function keepSession({ session, admin, user }) {
  const other = !!worksFor && worksFor !== (user || "owner");
  worksFor = user || "owner";
  sessionStorage.setItem(KEY, session);
  sessionStorage.setItem(KEY + "-admin", admin ? "1" : "");
  sessionStorage.setItem(KEY + "-user", user || "");
  return other;
}

function forgetSession() {
  for (const k of [KEY, KEY + "-admin", KEY + "-user", KEY + "-viewing"]) sessionStorage.removeItem(k);
}

// An admin may look at another account's workflows. Only the Workflows
// screens send their calls there, through there(); every other screen, and
// the sidebar, stay with the admin's own account.
export const viewing = () => sessionStorage.getItem(KEY + "-viewing") || "";
export const setViewing = (name) => (name ? sessionStorage.setItem(KEY + "-viewing", name) : sessionStorage.removeItem(KEY + "-viewing"));
const THERE = /^\/v1\/(workflows|workflow-runs|workflow-nodes|workflow-test|agents)(\/|\?|$)/;
export const there = (path) => (viewing() && viewing() !== userName() && THERE.test(path)
  ? "/v1/accounts/" + encodeURIComponent(viewing()) + path.slice(3) : path);

// signInWithPassword signs in with an account's name and password, and a
// code for an account with two-step sign-in. When one is needed and was not
// given, the error's code is "code_required". It says whether the page has
// worked for someone else, whose work must be cleared from it.
export async function signInWithPassword(name, password, code = "") {
  const res = await fetch("/v1/login", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(code ? { name, password, code } : { name, password }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const error = new Error(data.error ? data.error.message : "Could not sign in: " + res.status);
    error.code = data.error ? data.error.code : "";
    throw error;
  }
  return keepSession(data);
}

// signOut ends this browser's session.
export async function signOut() {
  try {
    await send("POST", "/v1/logout");
  } catch {
    // Signed out either way.
  }
  forgetSession();
}

// renewSession keeps the new session given after a password change.
export const renewSession = (data) => keepSession(data);

export function isSignedIn() { return !!sessionStorage.getItem(KEY); }
export const isAdmin = () => !!sessionStorage.getItem(KEY + "-admin");
export function userName() { return sessionStorage.getItem(KEY + "-user") || "owner"; }
// A member works with their own agents and workflows, within what an admin allows.
export const isMember = () => isSignedIn() && !isAdmin() && userName() !== "owner";
// canBuild says whether this browser may make and change agents and workflows.
export const canBuild = () => isAdmin() || isMember();
export const enc = encodeURIComponent;

// allEvents returns the events after the given sequence number.
export async function allEvents(path, after = 0) {
  const events = [];
  for (;;) {
    const page = (await api("GET", path + "/events?after=" + after)).events;
    if (!page.length) return events;
    events.push(...page);
    after = page[page.length - 1].sequence;
  }
}
