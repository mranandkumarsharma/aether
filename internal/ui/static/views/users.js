// Accounts: your own (its password), and, for admins, everyone's.

import { button, el, empty, field } from "../core/dom.js";
import { api, enc, isAdmin, renewSession, userName } from "../core/api.js";
import { act, detail, draw, folding, forget } from "../core/page.js";
import { ago } from "../parts/words.js";
import { fact, pageTitle } from "../parts/activity.js";
import { avatar } from "../parts/agents.js";
import { commandText, readCommand } from "../parts/commands.js";

const secret = (label, autocomplete) => el("input", { type: "password", autocomplete, "aria-label": label });

// The form to change your password is built once, so that typing survives
// redraws, and once more when a first password is set: from then on it asks for
// the current one.
let passwordCard;
let cardHasPassword;
const passwordNotice = el("p", { class: "notice" });
function passwordForm(hasPassword) {
  if (passwordCard && cardHasPassword === hasPassword) return passwordCard;
  cardHasPassword = hasPassword;
  const current = secret("Current password", "current-password");
  const next = secret("New password", "new-password");
  const again = secret("New password again", "new-password");
  const notice = passwordNotice;
  const save = act(button("Change password", { class: "primary" }), async () => {
    notice.className = "notice";
    notice.textContent = "";
    if (next.value !== again.value) throw new Error("The two new passwords differ.");
    renewSession(await api("POST", "/v1/me/password", { current: current.value, new: next.value }));
    current.value = next.value = again.value = "";
    notice.textContent = "Changed. Other browsers signed in as you are signed out.";
  });
  passwordCard = el("section", { class: "card" },
    el("h2", {}, hasPassword ? "Change your password" : "Set a password"),
    el("p", { class: "muted" }, hasPassword ? "At least 12 characters. Every other browser signed in as you is signed out."
      : "With a password you can sign in from the sign-in page, not only with aether ui on this Mac."),
    hasPassword && field("Current password", current), field("New password", next), field("New password again", again),
    el("div", { class: "actions" }, save), notice);
  return passwordCard;
}

// Two-step sign-in, as it is being set up: the secret for the app, then the
// recovery codes, which are shown only once.
let setup = null;
let shownCodes = null;

function twoStepCard(me) {
  const head = (state) => el("div", { class: "cardhead" }, el("h2", {}, "Two-step sign-in"), el("span", { class: "chip" }, state));
  const about = el("p", { class: "muted" }, "After your password, Aether asks for a code from an authenticator app on your phone, such as Apple Passwords, 1Password, or Google Authenticator.");
  if (!me.has_password) {
    return el("section", { class: "card" }, head("off"), about, el("p", { class: "muted" }, "Set a password first: this is a second step after it."));
  }
  if (shownCodes) {
    const done = button("I have kept them", { class: "primary" });
    done.addEventListener("click", () => { shownCodes = null; forget(detail); showAccount(); });
    return el("section", { class: "card attention" }, head("on"),
      el("p", {}, "Keep these recovery codes somewhere safe, such as your password manager. Each signs you in once, in place of a code, if you lose your phone. They are shown only now."),
      el("pre", { class: "recovery" }, shownCodes.join("\n")),
      el("div", { class: "actions" }, done,
        act(button("Copy them"), () => navigator.clipboard.writeText(shownCodes.join("\n")))));
  }
  if (me.two_step) {
    const password = secret("Password, to turn it off", "current-password");
    const off = act(button("Turn off two-step sign-in", { class: "danger" }), async () => {
      await api("POST", "/v1/me/two-step/disable", { password: password.value });
      forget(detail);
      showAccount();
    });
    return el("section", { class: "card" }, head("on"), about,
      el("p", {}, (me.recovery_left || 0) + " recovery " + (me.recovery_left === 1 ? "code" : "codes") + " left."),
      field("Your password, to turn it off", password), el("div", { class: "actions" }, off));
  }
  if (setup) {
    const code = el("input", { type: "text", inputmode: "numeric", autocomplete: "one-time-code", "aria-label": "Code from the app", placeholder: "123456" });
    const on = act(button("Turn on", { class: "primary" }), async () => {
      const made = await api("POST", "/v1/me/two-step/enable", { code: code.value.trim() });
      setup = null;
      shownCodes = made.recovery_codes;
      forget(detail);
      showAccount();
    });
    return el("section", { class: "card" }, head("setting up"),
      el("ol", { class: "steps" },
        el("li", {}, "In your authenticator app, add an account with this key: ",
          el("code", { class: "totpkey", "aria-label": "Key for the app" }, setup.secret.match(/.{1,4}/g).join(" ")),
          " (or ", el("a", { href: setup.uri }, "open it in the app"), ")."),
        el("li", {}, "Write the six-digit code the app shows.")),
      field("Code from the app", code), el("div", { class: "actions" }, on));
  }
  const start = act(button("Set it up", { class: "primary" }), async () => {
    setup = await api("POST", "/v1/me/two-step");
    forget(detail);
    showAccount();
  });
  return el("section", { class: "card" }, head("off"), about, el("div", { class: "actions" }, start));
}

export async function showAccount() {
  const me = await api("GET", "/v1/me");
  draw(detail, ["account", me, setup && setup.secret, !!shownCodes], () => el("div", { class: "page" },
    pageTitle("agent", "person", me.name, [me.admin ? "Admin" : "Member", me.has_password ? "Has a password" : "No password yet",
      me.two_step ? "Two-step sign-in on" : null].filter(Boolean)),
    passwordForm(me.has_password), twoStepCard(me)));
}

// The form to add an account, kept across redraws.
let addCard;
function addForm() {
  if (addCard) return addCard;
  const name = el("input", { type: "text", "aria-label": "New account's name", placeholder: "ana", autocomplete: "off", autocapitalize: "none" });
  const password = secret("New account's password", "new-password");
  const role = el("select", { "aria-label": "Role" }, el("option", { value: "member" }, "Member"), el("option", { value: "admin" }, "Admin"));
  const notice = el("p", { class: "notice" });
  const add = act(button("Add account", { class: "primary" }), async () => {
    notice.className = "notice";
    const made = await api("POST", "/v1/users", { name: name.value.trim(), password: password.value, role: role.value });
    notice.textContent = "Added " + made.name + " as " + (made.role === "admin" ? "an admin" : "a member") + ". Give them their name and password.";
    name.value = password.value = "";
    // The next account starts as a member again, the safer choice.
    role.value = "member";
  });
  addCard = el("section", { class: "card addserver" },
    el("h2", {}, "Add an account"),
    el("p", { class: "muted" }, "Each person signs in with their own name and password. Admins manage accounts; members work with their own agents and workflows."),
    field("Name", name), field("Password, at least 12 characters", password), field("Role", role),
    el("div", { class: "actions" }, add), notice);
  return addCard;
}

// What a member's agents may reach, in a few words.
function reach(g) {
  const parts = [];
  const n = (count, one, many) => count + " " + (count === 1 ? one : many);
  if ((g.read || []).length) parts.push("reads " + n(g.read.length, "folder", "folders"));
  if ((g.write || []).length) parts.push("changes " + n(g.write.length, "folder", "folders"));
  if ((g.hosts || []).length) parts.push(n(g.hosts.length, "web site", "web sites"));
  if ((g.commands || []).length) parts.push(n(g.commands.length, "command", "commands"));
  if (g.notify) parts.push("notifications");
  return parts.length ? parts.join(" · ") : "Reaches nothing outside Aether";
}

const lines_ = (text) => text.split("\n").map((l) => l.trim()).filter(Boolean);

// accessForm sets what a member's agents may reach.
function accessForm(u) {
  const g = u.grants || {};
  const box = (label, value, placeholder) => {
    const node = el("textarea", { rows: 2, "aria-label": label + " for " + u.name, placeholder });
    node.value = value;
    return field(label, node);
  };
  const read = box("Folders they may read", (g.read || []).join("\n"), "~/Documents/shared");
  const write = box("Folders they may change, with approval", (g.write || []).join("\n"), "~/Documents/shared/out");
  const hosts = box("Web sites", (g.hosts || []).join("\n"), "example.com");
  const commands = box("Commands, as name = program arguments", (g.commands || []).map(commandText).join("\n"),
    "count-words = /usr/bin/wc -w");
  const notify = el("input", { type: "checkbox", checked: !!g.notify, "aria-label": "Notifications for " + u.name });
  const save = act(button("Save access", { class: "primary" }), () => api("PUT", "/v1/users/" + enc(u.name) + "/grants", {
    read: lines_(read.querySelector("textarea").value),
    write: lines_(write.querySelector("textarea").value),
    hosts: lines_(hosts.querySelector("textarea").value),
    commands: lines_(commands.querySelector("textarea").value).map(readCommand),
    notify: notify.checked,
  }));
  return folding("access-" + u.name, { class: "more access" }, "Access: " + reach(g),
    el("p", { class: "muted" }, "Every agent acts with this Mac account's permissions. " + u.name +
      "'s agents reach only what is listed here; taking something away stops agents already made, at their next step."),
    el("div", { class: "two" }, read, write), el("div", { class: "two" }, hosts, commands),
    el("label", { class: "inline" }, notify, "May show notifications on this Mac"),
    el("div", { class: "actions" }, save));
}

function userRow(u) {
  const path = "/v1/users/" + enc(u.name);
  const me = u.name === userName();
  const reset = act(button("Reset password", { class: "quiet" }), async () => {
    const password = window.prompt("A new password for " + u.name + ", at least 12 characters:");
    if (password) await api("PATCH", path, { password });
  });
  const member = u.role !== "admin";
  return el("div", { class: "userrow" + (u.disabled ? " off" : "") },
    avatar(u.name, true),
    el("span", { class: "who" }, el("span", {}, el("strong", {}, u.name), me && el("span", { class: "muted" }, " (you)")),
      el("span", { class: "muted" }, (u.disabled ? "Disabled" : u.has_password ? "Can sign in" : "No password yet") +
        (u.two_step ? " · two-step sign-in" : "") + " · added " + ago(u.created_at))),
    el("span", { class: "role " + u.role }, u.role === "admin" ? "Admin" : "Member"),
    el("span", { class: "acts" },
    u.name !== "owner" && act(button(u.role === "admin" ? "Make member" : "Make admin", { class: "quiet" }),
      () => api("PATCH", path, { role: u.role === "admin" ? "member" : "admin" })),
    u.name !== "owner" && act(button(u.disabled ? "Enable" : "Disable", { class: "quiet" }), () => api("PATCH", path, { disabled: !u.disabled })),
    reset,
    u.two_step && !me && act(button("Turn off two-step", { class: "quiet", title: "For someone who lost their phone and recovery codes" }), async () => {
      if (!window.confirm("Turn off two-step sign-in for " + u.name + "? They sign in with their password alone until they set it up again.")) return;
      await api("PATCH", path, { two_step: false });
    }),
    u.name !== "owner" && act(button("Remove", { class: "danger" }), async () => {
      if (!window.confirm("Remove the account " + u.name + "? They can no longer sign in.")) return;
      await api("DELETE", path);
    })),
    member && el("div", { class: "accessrow" }, accessForm(u)));
}

export async function showUsers() {
  if (!isAdmin()) return draw(detail, "no", () => empty("Not allowed here", "Only admins manage accounts."));
  const { users } = await api("GET", "/v1/users");
  if (!document.getElementById("accounts")) {
    forget(detail);
    draw(detail, "users", () => el("div", { class: "page broad" },
      pageTitle("agent", "person", "Users", ["The people who may sign in", "Each has their own name and password"]),
      el("div", { class: "connections" }, el("div", { id: "accounts" }), addForm())));
  }
  const box = document.getElementById("accounts");
  if (box) {
    draw(box, users, () => el("section", { class: "card flush" },
      el("div", { class: "cardhead" }, el("h2", {}, "Accounts"), el("span", { class: "muted" }, fact(users.length, users.length === 1 ? "account" : "accounts"))),
      el("div", { class: "rows" }, users.map(userRow))));
  }
}
