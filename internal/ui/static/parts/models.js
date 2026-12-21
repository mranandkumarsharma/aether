// The models to choose from, as the daemon lists them: each says whether its
// provider has an API key, so the page never offers one that cannot answer.

import { api } from "../core/api.js";
import { el } from "../core/dom.js";
import { modelName } from "./words.js";

export const models = () => api("GET", "/v1/models").then((r) => r.models);

// modelPicker chooses a model: those with a key first, the others shown but
// not choosable, with how to add a key. The current model stays offered, even
// one not listed. first, when given, is a [value, words] option put first.
export function modelPicker(list, current, first) {
  const sorted = [...list].sort((a, b) => Number(b.ready) - Number(a.ready));
  const select = el("select", {}, first && el("option", { value: first[0] }, first[1]),
    sorted.map((m) => el("option", { value: m.id, disabled: !m.ready && m.id !== current, title: m.hint || false },
      m.label + (m.ready ? "" : " — no key"))));
  if (current && !sorted.some((m) => m.id === current)) select.append(el("option", { value: current }, modelName(current)));
  select.value = current || (first ? first[0] : (sorted.find((m) => m.ready) || {}).id || "");
  return select;
}

// noKeyNote says how to add a key when no model has one.
export function noKeyNote(list) {
  if (list.some((m) => m.ready)) return null;
  const hint = (list.find((m) => m.hint) || {}).hint;
  return el("p", { class: "muted" }, "No model has an API key yet, so none can answer.", hint ? " " + hint.replace(/^no API key; /, "To add one, ") + "." : "");
}
