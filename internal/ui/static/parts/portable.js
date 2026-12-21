// Taking a workflow out of Aether as a file, and bringing one in. The file is the
// same JSON that `aether workflow add` reads. Timers always come in switched off,
// since a file from somewhere else should not start work by itself.

import { el } from "../core/dom.js";

const MAX_FILE = 1 << 20;

// The workflow as a file holds it.
export function exportable(definition) {
  return {
    name: definition.name,
    params: definition.params || [],
    limits: definition.limits || {},
    steps: definition.steps,
    triggers: (definition.triggers || []).map(({ enabled, ...timer }) => timer),
  };
}

// saveFile offers a workflow to be saved as name.json.
export function saveFile(definition) {
  download(definition.name + ".json", exportable(definition));
}

// download saves a value as a JSON file in the browser's downloads.
export function download(name, value) {
  const blob = new Blob([JSON.stringify(value, null, 2) + "\n"], { type: "application/json" });
  const link = el("a", { href: URL.createObjectURL(blob), download: name });
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(link.href), 5000);
}

const NOT_READABLE = "That file is not a workflow Aether can read. It should be JSON with a name and steps.";

// readFile reads a workflow file into what the builder opens. The daemon checks
// it fully when it is saved; this only makes sure there is something to show.
export async function readFile(file) {
  if (!file) throw new Error("Choose a file.");
  if (file.size > MAX_FILE) throw new Error("That file is larger than 1 MiB.");
  let data;
  try {
    data = JSON.parse(await file.text());
  } catch {
    throw new Error(NOT_READABLE);
  }
  const listOf = (value) => (Array.isArray(value) ? value : []);
  const objects = (steps) => steps.every((s) => s && typeof s === "object" && typeof s.id === "string" && typeof s.type === "string");
  if (!data || typeof data !== "object" || typeof data.name !== "string" || !Array.isArray(data.steps) ||
      !data.steps.length || !objects(data.steps)) {
    throw new Error(NOT_READABLE);
  }
  return {
    id: "", name: data.name, params: listOf(data.params).filter((p) => typeof p === "string"),
    limits: data.limits && typeof data.limits === "object" ? data.limits : {},
    steps: data.steps,
    triggers: listOf(data.triggers).filter((t) => t && typeof t === "object").map((t) => ({ ...t, enabled: false })),
  };
}
