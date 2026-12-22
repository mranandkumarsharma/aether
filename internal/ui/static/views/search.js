// Search: find passages in the folders you chose, by words and by meaning,
// and look after those folders. Agents search the same index with the
// search_index tool.

import { button, el, field, textBox } from "../core/dom.js";
import { api, canBuild, enc, isAdmin } from "../core/api.js";
import { act, detail, draw, refresh, route } from "../core/page.js";
import { ago } from "../parts/words.js";
import { icon } from "../parts/icons.js";
import { fact, pageTitle } from "../parts/activity.js";

// What was searched last, and what it found, kept across redraws.
const last = { query: "", result: null, error: "" };
const typed = { folder: "", embedder: "" };

// Models that make vectors, offered as suggestions; any local: model works.
const SUGGESTED = ["local:nomic-embed-text", "local:embeddinggemma", "gemini:gemini-embedding-001"];

function howFound(found) {
  const words = { words: "by words", meaning: "by meaning", both: "by words and meaning" };
  return words[found] || "";
}

function hitCard(h) {
  const where = h.path + ":" + h.start_line + (h.end_line !== h.start_line ? "–" + h.end_line : "");
  const copy = button("Copy path", { class: "quiet", title: "Copy where it is" });
  copy.addEventListener("click", () => navigator.clipboard && navigator.clipboard.writeText(h.path));
  return el("article", { class: "card hit" },
    el("div", { class: "hithead" },
      el("span", { class: "tint search", "aria-hidden": "true" }, icon("search", 14)),
      el("div", { class: "words" },
        el("div", { class: "where" }, where),
        el("div", { class: "muted" }, [h.heading, howFound(h.found), "changed " + ago(h.modified)].filter(Boolean).join(" · "))),
      copy),
    el("pre", { class: "hittext" }, h.text));
}

function sourceRow(s) {
  const how = s.embedder
    ? "Words and meaning · " + s.embedder + " · " + s.embedded + " of " + s.passages + " passages ready"
    : "Words only";
  const counts = s.files + (s.files === 1 ? " file, " : " files, ") + s.passages + " passages" +
    (s.skipped ? ", " + s.skipped + " skipped" : "") + (s.failed ? ", " + s.failed + " could not be read" : "");
  const model = textBox("Words only");
  model.value = s.embedder || "";
  model.setAttribute("aria-label", "Model for " + s.folder);
  model.setAttribute("list", "embedders");
  return el("div", { class: "srcrow" },
    el("div", { class: "words" },
      el("div", { class: "strong" }, s.folder),
      el("div", { class: "muted" }, counts + " · " + how + " · " + (s.scanned_at ? "scanned " + ago(s.scanned_at) : "not scanned yet")),
      s.problem && el("div", { class: "warn" }, s.problem)),
    canBuild() && el("div", { class: "acts" }, model,
      act(button("Set model"), () => api("PATCH", "/v1/search/sources/" + enc(s.id), { embedder: model.value.trim() })),
      act(button("Remove", { class: "danger", "aria-label": "Stop searching " + s.folder }),
        () => api("DELETE", "/v1/search/sources/" + enc(s.id)))));
}

function addForm() {
  const folder = textBox("/Users/you/Documents/notes");
  folder.value = typed.folder;
  folder.setAttribute("aria-label", "Folder to search");
  folder.addEventListener("input", () => { typed.folder = folder.value; });
  const model = textBox("Words only, or such as local:nomic-embed-text");
  model.value = typed.embedder;
  model.setAttribute("aria-label", "Model that makes vectors");
  model.setAttribute("list", "embedders");
  model.addEventListener("input", () => { typed.embedder = model.value; });
  const add = act(button("Add folder", { class: "primary" }), async () => {
    if (!folder.value.trim()) throw new Error("Give the folder's full path.");
    await api("POST", "/v1/search/sources", { folder: folder.value.trim(), embedder: model.value.trim() });
    typed.folder = typed.embedder = "";
  });
  return el("section", { class: "card" },
    el("h2", {}, "Add a folder"),
    el("p", { class: "muted" }, "Its text files are split into passages and kept current. Files that may hold secrets, hidden ones, and anything over 2 MB are never indexed." +
      (isAdmin() ? " A cloud model such as Gemini sends the folder's text to Google." : " Models on this Mac only; an admin may choose a cloud model.")),
    el("div", { class: "two" }, field("Folder", folder), field("Search by meaning with (optional)", model)), add);
}

export async function showSearch(id) {
  const fromAddress = id ? decodeURIComponent(id) : "";
  if (fromAddress && fromAddress !== last.query) {
    last.query = fromAddress;
    last.result = null;
  }
  const { sources } = await api("GET", "/v1/search/sources");
  if (last.query && !last.result && !last.error) {
    try {
      last.result = await api("POST", "/v1/search", { query: last.query, limit: 10 });
    } catch (e) {
      last.error = e.message;
    }
  }
  if (route().view !== "search") return;
  const box = textBox("What are you looking for?");
  box.value = last.query;
  box.setAttribute("aria-label", "Search your files");
  box.setAttribute("type", "search");
  const go = () => {
    const q = box.value.trim();
    if (!q) return;
    last.query = q;
    last.result = null;
    last.error = "";
    if (location.hash === "#search/" + enc(q)) refresh();
    else location.hash = "search/" + enc(q);
  };
  box.addEventListener("keydown", (e) => { if (e.key === "Enter") go(); });
  const passages = sources.reduce((n, s) => n + s.passages, 0);
  const res = last.result;
  draw(detail, ["search", last.query, res, last.error, sources], () => el("div", { class: "page broad" },
    pageTitle("search", "search", "Search", [fact(sources.length, sources.length === 1 ? "folder" : "folders"), fact(passages, "passages")],
      act(button("Scan now"), () => api("POST", "/v1/search/scan"))),
    el("datalist", { id: "embedders" }, SUGGESTED.map((m) => el("option", { value: m }))),
    el("div", { class: "searchbar" }, box, button("Search", { class: "primary", onclick: go })),
    last.error && el("p", { class: "warn" }, last.error),
    res && res.note && el("p", { class: "note" }, res.note),
    res && (res.hits.length
      ? el("div", { class: "hits" }, res.hits.map(hitCard))
      : el("p", { class: "muted" }, sources.length ? "Nothing in your folders matches. Try other words." : "Add a folder below to search it.")),
    el("section", { class: "card flush" },
      el("h2", { class: "padded" }, "Folders searched"),
      sources.length ? sources.map(sourceRow) : el("p", { class: "muted padded" }, "None yet. Agents with the search_index tool find passages in these folders, within the folders each may read.")),
    canBuild() && addForm()));
}
