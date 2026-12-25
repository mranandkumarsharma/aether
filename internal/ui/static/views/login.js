// Signing in: an account's name and password. On this Mac, `aether ui` signs
// the owner in without one.

import { button, el } from "../core/dom.js";
import { signInWithPassword } from "../core/api.js";
import { detail, draw, refresh } from "../core/page.js";

let form;

function loginForm() {
  if (form) return form;
  const name = el("input", { type: "text", autocomplete: "username", "aria-label": "Name", placeholder: "Your name", autocapitalize: "none", spellcheck: "false" });
  const password = el("input", { type: "password", autocomplete: "current-password", "aria-label": "Password", placeholder: "Password" });
  // Shown once the password was right, for an account with two-step sign-in.
  const code = el("input", { type: "text", inputmode: "numeric", autocomplete: "one-time-code", "aria-label": "Code",
    placeholder: "123456, or a recovery code", autocapitalize: "none", spellcheck: "false" });
  const codeRow = el("label", { hidden: true }, "Code from your authenticator app", code);
  const problem = el("p", { class: "notice error", role: "alert" });
  const go = button("Sign in", { class: "primary wide" });
  const submit = async () => {
    problem.textContent = "";
    if (!name.value.trim() || !password.value) {
      problem.textContent = "Write your name and password.";
      return;
    }
    go.disabled = true;
    try {
      const other = await signInWithPassword(name.value.trim(), password.value, codeRow.hidden ? "" : code.value.trim());
      password.value = code.value = "";
      form = null;
      location.hash = "home";
      // What the last person typed, found and opened goes with the page.
      if (other) location.reload();
      else refresh();
    } catch (error) {
      if (error.code === "code_required") {
        codeRow.hidden = false;
        problem.textContent = "";
        code.focus();
      } else {
        problem.textContent = error.message;
      }
    }
    go.disabled = false;
  };
  go.addEventListener("click", submit);
  for (const box of [name, password, code]) box.addEventListener("keydown", (e) => { if (e.key === "Enter") submit(); });
  const node = el("div", { class: "signin" },
    el("div", { class: "card signincard" },
      el("div", { class: "brand big" }, el("span", { class: "logo" }, "æ"), el("span", {}, "Aether")),
      el("h1", {}, "Sign in to Aether"),
      el("p", { class: "muted" }, "Your agents, runs, and workflows."),
      el("label", {}, "Name", name), el("label", {}, "Password", password), codeRow,
      go, problem),
    el("p", { class: "muted signinfoot" }, "On this Mac, run ", el("code", {}, "aether ui"), " to sign in as the owner. Ask an admin for an account."));
  // The cursor starts in Name, unless someone is already typing in the form.
  requestAnimationFrame(() => { if (!node.contains(document.activeElement)) name.focus(); });
  form = node;
  return node;
}

export function showLogin() {
  draw(detail, "login", loginForm);
}
