// The Chat screen: talk with an agent, turn by turn. Each chat has settings
// of its own, behind the sliders button: a model in place of the agent's,
// notes added to its instructions, and a title. The agent does not change.

import { area, button, el, empty, field, filled, textBox } from "../core/dom.js";
import { markdown } from "../core/markdown.js";
import { api, enc } from "../core/api.js";
import { act, decision, detail, draw, folding, list, refresh, route } from "../core/page.js";
import { ago, finished, modelName, stateOf, subject, toolWords } from "../parts/words.js";
import { modelPicker, models } from "../parts/models.js";
import { agentNames, agents, avatar, picked } from "../parts/agents.js";
import { approvalCard } from "../parts/approvals.js";
import { icon } from "../parts/icons.js";
import { idWithCopy } from "../parts/activity.js";

const BUSY = ["QUEUED", "RUNNING", "WAITING_FOR_MODEL", "WAITING_FOR_TOOL"];

// What a finished turn did cannot change, so it is read once.
const turnDetail = new Map();
async function readTurn(x) {
  const known = turnDetail.get(x.id);
  if (known && known.state === x.state && finished(x.state)) return known;
  const path = "/v1/executions/" + enc(x.id);
  const [calls, approvals] = await Promise.all([
    api("GET", path + "/tool-invocations").then((r) => r.tool_invocations),
    x.state === "WAITING_FOR_APPROVAL" ? api("GET", path + "/approvals").then((r) => r.approvals) : [],
  ]);
  const got = { state: x.state, calls, approvals };
  if (turnDetail.size > 400) turnDetail.clear();
  turnDetail.set(x.id, got);
  return got;
}

// The message box, kept per chat so that typing survives redraws.
const boxes = new Map();
function composer(key, send, busy, extra = null) {
  let box = boxes.get(key);
  if (!box) {
    const input = area(1, "Message");
    input.setAttribute("aria-label", "Message");
    const go = button("", { class: "primary send", "aria-label": "Send", title: "Send (Enter)" });
    go.append(icon("up", 16));
    act(go, async () => {
      const text = input.value.trim();
      if (!text) return;
      // The box outlives the page that made it: send as the page now shown
      // says, such as to the agent picked there now.
      await boxes.get(key).send(text);
      input.value = "";
      input.style.height = "";
    });
    input.addEventListener("keydown", (event) => {
      if (event.key === "Enter" && !event.shiftKey && !event.isComposing) {
        event.preventDefault();
        go.click();
      }
    });
    // The box grows with what is written, up to a limit.
    input.addEventListener("input", () => {
      input.style.height = "";
      input.style.height = Math.min(input.scrollHeight, 220) + "px";
    });
    // Under the text: a place for a choice, such as the agent, and Send.
    const slot = el("div", { class: "chatslot" });
    box = { input, go, slot, node: el("div", { class: "chatbox" },
      el("div", { class: "chatfield" }, input, el("div", { class: "chatbar" }, slot, go)),
      el("div", { class: "muted hint" }, "Enter to send · Shift + Enter for a new line · it asks before changing anything")) };
    boxes.set(key, box);
  }
  box.send = send;
  if (box.slot.firstChild !== extra) box.slot.replaceChildren(...(extra ? [extra] : []));
  box.go.disabled = busy;
  box.go.title = busy ? "Wait for the answer" : "Send (Enter)";
  return box.node;
}

function toolLine(call) {
  const body = call.error || call.output || "";
  return folding(call.id, { class: "tool" },
    [el("span", { class: "dot " + stateOf(call.state)[1] }), el("span", { class: "what" }, toolWords(call.name)),
      el("span", { class: "on-what" }, subject(call.arguments))],
    el("pre", {}, "Request: " + call.arguments + (body ? "\n\n" + body.slice(0, 4000) : "")));
}

// The answer being written, for the turn at work.
let partial = { id: "", text: "" };
let following = "";

async function follow(chatId, turnId) {
  if (following === turnId) return;
  following = turnId;
  let state = "";
  try {
    while (route().view === "chat" && route().id === chatId && !document.hidden) {
      const latest = await api("GET", "/v1/executions/" + enc(turnId) + "/partial");
      if (latest.text && following === turnId) {
        partial = { id: turnId, text: latest.text };
        const box = document.getElementById("chatpartial");
        if (box) {
          box.replaceChildren(markdown(latest.text));
          stickToEnd();
        }
      }
      if (state && latest.state !== state) refresh();
      state = latest.state;
      if (!BUSY.includes(state)) break;
      await new Promise((resolve) => setTimeout(resolve, 250));
    }
  } catch {
    // The next refresh reports a daemon that cannot be reached.
  }
  if (following === turnId) following = "";
}

// The conversation stays scrolled to its end, unless you scrolled up to read,
// in which case it stays where you are.
let pinned = true;
let readingAt = 0;
function stickToEnd() {
  const scroller = detail.querySelector(".chatscroll");
  if (!scroller) return;
  if (!scroller.dataset.watched) {
    scroller.dataset.watched = "1";
    scroller.addEventListener("scroll", () => {
      pinned = scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 60;
      readingAt = scroller.scrollTop;
    }, { passive: true });
  }
  scroller.scrollTop = pinned ? scroller.scrollHeight : readingAt;
}

function copyButton(text) {
  const copy = button("", { title: "Copy the answer" });
  copy.append(icon("copy", 13), "Copy");
  copy.addEventListener("click", async () => {
    try {
      await navigator.clipboard.writeText(text);
      copy.lastChild.textContent = "Copied";
    } catch {
      copy.lastChild.textContent = "Select it";
    }
    setTimeout(() => { copy.lastChild.textContent = "Copy"; }, 1500);
  });
  return copy;
}

function turnView(x, more, agentName) {
  const thinking = BUSY.includes(x.state);
  const words = thinking && partial.id === x.id && partial.text;
  return el("div", { class: "turn" },
    el("div", { class: "msg mine" }, el("div", { class: "bubble" }, x.input)),
    el("div", { class: "msg theirs" }, avatar(agentName, true),
      el("div", { class: "said" },
        more.calls.length > 0 && el("div", { class: "activity" }, more.calls.map(toolLine)),
        more.approvals.filter((a) => a.state === "PENDING").map(approvalCard),
        x.output && el("div", { class: "bubble" }, markdown(x.output)),
        thinking && el("div", { class: "bubble", id: "chatpartial" }, words ? markdown(words) : el("span", { class: "typing", "aria-label": "Thinking" }, el("i"), el("i"), el("i"))),
        x.state === "WAITING_FOR_APPROVAL" && !more.approvals.some((a) => a.state === "PENDING") && el("p", { class: "muted" }, "Waiting for your approval."),
        x.state === "RECOVERY_REQUIRED" && el("p", { class: "muted" }, "A tool's outcome is unknown. ", el("a", { href: "#runs/" + x.id }, "Check it")),
        x.error && el("div", { class: "bubble failed" }, el("b", {}, "No answer. "), x.error),
        x.state === "CANCELLED" && el("p", { class: "muted" }, "Stopped."),
        finished(x.state) && el("div", { class: "turntools" },
          x.output && copyButton(x.output),
          el("a", { href: "#runs/" + x.id, title: "This answer's run, with its tool calls and events: " + x.id }, icon("runs", 13), "Run details")))));
}

// The settings of one chat, built again only when they change on the
// server, so that what you type survives an answer arriving meanwhile.
const opened = new Set();
const panels = new Map();
function settingsPanel(chat, agent) {
  const key = [chat.id, chat.model, chat.notes, chat.title].join("\n");
  const known = panels.get(chat.id);
  if (known && known.key === key) return known.node;
  const node = buildPanel(chat, agent);
  panels.set(chat.id, { key, node });
  return node;
}

function buildPanel(chat, agent) {
  const notes = filled(area(4, "Answer in short bullet points. Reply in Hindi. You are reviewing my resume…"), chat.notes || "");
  notes.setAttribute("aria-label", "Instructions for this chat");
  const title = filled(textBox("Title"), chat.title);
  title.setAttribute("aria-label", "Chat title");
  const save = act(button("Save", { class: "primary" }), async () => {
    await api("PATCH", "/v1/chats/" + enc(chat.id), { notes: notes.value, title: title.value });
    refresh();
  });
  return el("section", { class: "card chatsettings" },
    el("div", { class: "cardhead" }, el("h2", {}, "This chat"), el("span", { class: "muted" }, "The agent itself stays as it is")),
    el("div", { class: "field" }, el("span", { class: "label" }, "Model"),
      el("p", { class: "fixedmodel" }, modelName(chat.model || (agent ? agent.model : "")),
        el("span", { class: "muted" }, " · fixed for this chat; start a new chat to use another"))),
    field("Instructions for this chat", notes), field("Title", title),
    el("div", { class: "actions" }, save, el("span", { class: "muted" }, "Used from the next answer on.")),
    el("div", { class: "muted idline" }, "Chat ", idWithCopy(chat.id)));
}

// The recent chats, in the sidebar on every screen; id is the one open.
const SHOWN = 30;
export async function showChatList(id) {
  const { chats } = await api("GET", "/v1/chats");
  draw(list, ["chats", id, chats.slice(0, SHOWN).map((c) => [c.id, c.title, c.agent_id])], () => [
    ...chats.slice(0, SHOWN).map((c) =>
      el("a", { class: "item" + (c.id === id ? " on" : ""), href: "#chat/" + c.id,
        title: (c.title || "Untitled") + " · " + (agentNames.get(c.agent_id) || "removed agent") + " · " + ago(c.updated_at) },
        el("div", { class: "title" }, c.title || "Untitled"))),
    chats.length === 0 ? el("div", { class: "muted none" }, "No chats yet") : null,
    chats.length > SHOWN ? el("a", { class: "item more", href: "#runs" }, el("div", { class: "title" }, "All chats…")) : null,
  ]);
}

let chosenAgent = "";
// The model chosen for the next new chat; empty is the agent's own.
let chosenModel = "";
// The agents a new chat may use, so the model picker can name the default.
let pickable = [];
// defaultModelText says which model "the agent's own" is, by name.
const defaultModelText = (a) => (a ? modelName(a.model) + " (" + a.name + "'s default)" : "The agent's own model");
function choose(id) {
  chosenAgent = id;
  for (const b of detail.querySelectorAll(".chatagents button")) b.classList.toggle("on", b.dataset.agent === id);
  // The model picker names the agent's own model, which changes with the agent.
  const own = detail.querySelector('select[aria-label="Model for this chat"] option[value=""]');
  if (own) own.textContent = defaultModelText(pickable.find((a) => a.id === id));
}
function newChat(all, offered) {
  if (!all.length) {
    return draw(detail, ["chat-none"], () => el("div", { class: "page" },
      empty("No agents yet", "Chat with an agent once you have made one.",
        el("a", { class: "button primary", href: "#agents/new" }, "Create an agent"))));
  }
  // An agent picked elsewhere, such as just made, is the one to talk to.
  if (picked.agent && all.some((a) => a.id === picked.agent)) {
    chosenAgent = picked.agent;
    picked.agent = "";
  }
  if (!all.some((a) => a.id === chosenAgent)) chosenAgent = all[0].id;
  pickable = all;
  // The agent, by name only: its model is chosen, and named, in the picker beside it.
  const pick = el("select", { "aria-label": "Agent to chat with", title: "Agent: its instructions, tools and folders" }, all.map((a) => el("option", { value: a.id }, a.name)));
  pick.value = chosenAgent;
  const choices = all.slice(0, 6).map((a) => {
    const b = button("", { type: "button", "data-agent": a.id, title: "Chat with " + a.name });
    b.append(avatar(a.name, true), a.name, el("span", { class: "muted" }, modelName(a.model)));
    // The select and these buttons may come from different draws: go by the page.
    b.addEventListener("click", () => {
      const box = boxes.get("new");
      box.slot.querySelector("select").value = a.id;
      choose(a.id);
      box.input.focus();
    });
    return b;
  });
  pick.addEventListener("change", () => choose(pick.value));
  // The model is chosen now, and stays the chat's for good.
  const model = modelPicker(offered, chosenModel, ["", defaultModelText(all.find((a) => a.id === chosenAgent))]);
  model.setAttribute("aria-label", "Model for this chat");
  model.title = "Model: the agent's own, or another for this chat. Fixed once the chat starts";
  model.addEventListener("change", () => { chosenModel = model.value; });
  const box = composer("new", async (text) => {
    const made = await api("POST", "/v1/chats", model.value ? { agent_id: pick.value, message: text, model: model.value } : { agent_id: pick.value, message: text });
    chosenModel = "";
    pinned = true;
    location.hash = "chat/" + made.chat.id;
  }, false, el("div", { class: "chatpicks" }, pick, model));
  draw(detail, ["chat-new", all.map((a) => a.id)], () => el("div", { class: "chat" },
    el("div", { class: "chatscroll" }, el("div", { class: "chatstart" },
      el("span", { class: "tint agent", "aria-hidden": "true" }, icon("ask", 26)),
      el("h1", {}, "What can I help with?"),
      el("p", { class: "muted" }, "Pick an agent and write. It remembers the conversation, and asks before it changes anything."),
      all.length > 1 && el("div", { class: "chatagents" }, choices))),
    box));
  choose(chosenAgent);
}

export async function showChat(id) {
  const all = await agents();
  if (!id) return newChat(all, await models());

  const { chat, turns } = await api("GET", "/v1/chats/" + enc(id));
  const more = await Promise.all(turns.map(readTurn));
  const agent = (await api("GET", "/v1/agents")).agents.find((a) => a.id === chat.agent_id);
  const name = agent ? agent.name : agentNames.get(chat.agent_id) || "Agent";
  const last = turns[turns.length - 1];
  const busy = !!last && !finished(last.state);
  // What was streamed so far is kept only while that turn is still at work.
  if (!last || partial.id !== last.id || !BUSY.includes(last.state)) partial = { id: "", text: "" };
  const box = composer(chat.id, async (text) => {
    await api("POST", "/v1/chats/" + enc(chat.id) + "/messages", { message: text });
    pinned = true;
    refresh();
  }, busy);
  const showing = opened.has(chat.id);
  const sliders = button("", { class: "iconbtn" + (showing ? " on" : ""), "aria-label": "Customise this chat", title: "Customise this chat", "aria-expanded": String(showing) });
  sliders.append(icon("sliders", 17));
  sliders.addEventListener("click", () => {
    if (opened.has(chat.id)) opened.delete(chat.id); else opened.add(chat.id);
    refresh();
  });
  // Archiving puts a chat out of the list; a new message brings it back.
  const shelve = button("", { class: "iconbtn", "aria-label": chat.archived ? "Unarchive this chat" : "Archive this chat",
    title: chat.archived ? "Unarchive: put it back in the list" : "Archive: take it out of the list" });
  shelve.append(icon("archive", 17));
  act(shelve, async () => {
    await api("PATCH", "/v1/chats/" + enc(chat.id), { archived: !chat.archived });
    refresh();
  });
  // A chat whose last answer is still coming, or waiting for you, is kept.
  const remove = button("", { class: "iconbtn", "aria-label": "Delete this chat",
    title: busy ? "Wait for the answer, or stop it, first" : "Delete this chat and its messages" });
  remove.append(icon("trash", 17));
  remove.disabled = busy;
  act(remove, async () => {
    if (!window.confirm("Delete the chat " + (chat.title || "Untitled") + " and all its messages? This cannot be undone.")) return;
    // What the chat saved to the agent's memory outlives it, unless you say.
    const { memories } = await api("GET", "/v1/chats/" + enc(chat.id) + "/memories");
    const n = memories.length;
    const forget = n > 0 && window.confirm("In this chat, " + name + " saved " + (n === 1 ? "1 thing" : n + " things") + " to its memory:\n\n"
      + memories.slice(0, 8).map((m) => "• " + m.text.slice(0, 120)).join("\n") + (n > 8 ? "\n…" : "")
      + "\n\nForget " + (n === 1 ? "it" : "them") + " too? OK forgets; Cancel keeps " + (n === 1 ? "it" : "them") + ".");
    // Away first, so that a redraw the delete sets off never asks for it.
    location.hash = "chat";
    try {
      await api("DELETE", "/v1/chats/" + enc(chat.id) + (forget ? "?forget=true" : ""));
    } catch (error) {
      location.hash = "chat/" + chat.id;
      throw error;
    }
  });
  const signature = [chat, busy, turns.map((x) => [x.id, x.state, (x.output || "").length]), more.map((m) => [m.calls.length, m.approvals.length]), showing];
  draw(detail, ["chat", signature], () => el("div", { class: "chat" },
    el("div", { class: "chathead" },
      avatar(name, true),
      el("div", { class: "words" }, el("h1", {}, chat.title || "Chat"),
        el("div", { class: "sub" }, name, " · ", modelName(chat.model || (agent ? agent.model : "")),
          chat.notes ? el("span", { class: "chip" }, "custom instructions") : null,
          chat.archived ? el("span", { class: "chip" }, "archived") : null)),
      shelve, remove, sliders),
    showing && settingsPanel(chat, agent),
    el("div", { class: "chatscroll" }, el("div", { class: "turns" }, turns.map((x, i) => turnView(x, more[i], name)))),
    box));
  stickToEnd();
  if (busy && BUSY.includes(last.state)) follow(chat.id, last.id);
}
