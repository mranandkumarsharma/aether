// What the page knows about agents.

import { api, enc } from "../core/api.js";
import { el } from "../core/dom.js";

// avatar is an agent's initial in a square. Each agent keeps one colour,
// picked from its name, so it is easy to spot.
export function avatar(name, small = false) {
  let h = 0;
  for (const c of name) h = (h * 31 + c.codePointAt(0)) >>> 0;
  return el("span", { class: "avatar hue" + (h % 8) + (small ? " small" : ""), "aria-hidden": "true" }, [...name][0] || "?");
}

// An agent to preselect when a new run is written.
export const picked = { agent: "" };

export const agentNames = new Map();
const modelOf = new Map();
// Test models are for the automated tests, not agents a person made to use.
const isTest = (model) => String(model).startsWith("fake:");

export async function agents(path = "/v1/agents") {
  const { agents } = await api("GET", path);
  for (const a of agents) {
    agentNames.set(a.id, a.name);
    modelOf.set(a.id, a.model);
  }
  return agents.filter((a) => !isTest(a.model));
}

// realRuns leaves out runs of test models, including those of removed agents.
export async function realRuns(executions) {
  for (const x of executions) {
    if (!modelOf.has(x.agent_id)) {
      const a = await api("GET", "/v1/agents/" + enc(x.agent_id));
      agentNames.set(a.id, a.name);
      modelOf.set(a.id, a.model);
    }
  }
  return executions.filter((x) => !isTest(modelOf.get(x.agent_id)));
}
