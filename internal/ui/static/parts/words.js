// Words and marks for states, tools, models, and times.

import { el } from "../core/dom.js";

const STATES = {
  QUEUED: ["Queued", "busy"], RUNNING: ["Working", "busy"], WAITING_FOR_MODEL: ["Thinking", "busy"],
  WAITING_FOR_TOOL: ["Using a tool", "busy"], WAITING_FOR_APPROVAL: ["Needs approval", "wait"],
  RECOVERY_REQUIRED: ["Needs a check", "wait"], COMPLETED: ["Done", "ok"], DONE: ["Done", "ok"],
  FAILED: ["Failed", "bad"], CANCELLED: ["Cancelled", ""], PENDING: ["Not started", ""],
  SLEEPING: ["Sleeping", "busy"], SUCCEEDED: ["Done", "ok"], DENIED: ["Denied", "bad"], UNKNOWN: ["Unknown", "wait"],
  REQUESTED: ["Requested", ""], AUTHORIZED: ["Approved", "busy"], NEEDS_ANSWER: ["Needs your answer", "wait"],
};
export const stateOf = (state) => STATES[state] || [state, ""];
export const pill = (state) => el("span", { class: "pill " + stateOf(state)[1] }, stateOf(state)[0]);
export const dot = (state) => el("span", { class: "dot " + stateOf(state)[1], title: stateOf(state)[0] });
// What a workflow run shows: that it is held until you act, when it is.
export const runState = (run) => run.needs || run.state;
export const finished = (state) => ["COMPLETED", "FAILED", "CANCELLED"].includes(state);

// Each says what the tool does, as it reads both in "Allow this?" and in a list
// of what an agent may do.
const TOOL_WORDS = {
  list_files: "List files", read_file: "Read a file", search_files: "Search files", search_index: "Search the index", write_file: "Write a file",
  edit_file: "Edit a file", git_log: "Read git history", git_show: "Read a commit", recall: "Search memory",
  recall_runs: "Search earlier runs", remember: "Save to memory", web_fetch: "Read a web page", http_request: "Send a web request",
  run_command: "Run a command", load_skill: "Load a skill", find_files: "Find files", make_folder: "Create a folder",
  move_file: "Move a file", trash_file: "Move a file to the Trash", current_time: "Check the date",
  notify: "Show a notification", run_python: "Run code",
  reminders_add: "Add a reminder", reminders_list: "Read reminders", calendar_add: "Add a calendar event",
  calendar_list: "Read the calendar", calendar_update: "Change a calendar event",
  calendar_delete: "Delete a calendar event", calendar_free: "Find free time", notes_add: "Make a note", mail_draft: "Draft an email",
  mail_send: "Send an email", mail_list: "Read the inbox", mail_read: "Read an email",
  clipboard_copy: "Copy to the clipboard", open_link: "Open a link", speak: "Say it aloud",
};
export const toolWords = (name) => TOOL_WORDS[name] || name.replace("__", " › ");

export function subject(argumentsText) {
  try {
    const a = JSON.parse(argumentsText);
    // A move names both ends; a mail search names only a sender.
    if (a.from && a.to) return a.from + " → " + a.to;
    if (a.from) return "from " + a.from + (a.subject ? ": " + a.subject : "");
    return a.path || a.query || a.url || a.name || a.fact || a.commit || a.title ||
      (a.to ? "to " + a.to + (a.subject ? ": " + a.subject : "") : "") || a.subject || "";
  } catch {
    return "";
  }
}

export function ago(value) {
  const seconds = (Date.now() - new Date(value)) / 1000;
  if (seconds < 60) return "just now";
  if (seconds < 3600) return Math.floor(seconds / 60) + " min ago";
  if (seconds < 86400) return Math.floor(seconds / 3600) + " h ago";
  return new Date(value).toLocaleDateString();
}

// The models an agent or a chat can be given.
export const modelName = (model) => model.replace(/^groq:(openai\/)?/, "Groq · ").replace(/^gemini:/, "Gemini · ").replace(/^local:/, "Local · ");
