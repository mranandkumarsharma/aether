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
      await signInWithPassword(name.value.trim(), password.value);
      password.value = "";
      form = null;
      location.hash = "home";
      refresh();
    } catch (error) {
      problem.textContent = error.message;
    }
    go.disabled = false;
  };
  go.addEventListener("click", submit);
  for (const box of [name, password]) box.addEventListener("keydown", (e) => { if (e.key === "Enter") submit(); });
  form = el("div", { class: "signin" },
    el("div", { class: "card signincard" },
      el("div", { class: "brand big" }, el("span", { class: "logo" }, "æ"), el("span", {}, "Aether")),
      el("h1", {}, "Sign in to Aether"),
      el("p", { class: "muted" }, "Your agents, runs, and workflows."),
      el("label", {}, "Name", name), el("label", {}, "Password", password),
      go, problem),
    el("p", { class: "muted signinfoot" }, "On this Mac, run ", el("code", {}, "aether ui"), " to sign in as the owner. Ask an admin for an account."));
  requestAnimationFrame(() => name.focus());
  return form;
}

export function showLogin() {
  draw(detail, "login", loginForm);
}
