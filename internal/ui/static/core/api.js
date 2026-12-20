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
  if (res.status === 401) throw new Error("Signed out. Run ./scripts/start.sh again.");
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
  if (res.ok) {
    const { session, admin } = await res.json();
    sessionStorage.setItem(KEY, session);
    sessionStorage.setItem(KEY + "-admin", admin ? "1" : "");
  }
}

export const isSignedIn = () => !!sessionStorage.getItem(KEY);
export const isAdmin = () => !!sessionStorage.getItem(KEY + "-admin");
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
