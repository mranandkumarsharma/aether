// What the page knows about agents.

import { api, enc } from "../core/api.js";

// An agent to preselect when a new run is written.
export const picked = { agent: "" };

export const agentNames = new Map();
const modelOf = new Map();
// Test models are for the automated tests, not agents a person made to use.
const isTest = (model) => String(model).startsWith("fake:");

export async function agents() {
  const { agents } = await api("GET", "/v1/agents");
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
