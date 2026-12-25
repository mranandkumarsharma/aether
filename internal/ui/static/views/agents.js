// The Agents screen.

import { area, button, el, empty, field, filled, heading, lines, textBox } from "../core/dom.js";
import { api, canBuild, enc, isMember } from "../core/api.js";
import { act, detail, draw, folding, forget } from "../core/page.js";
import { ago, modelName, pill, toolWords } from "../parts/words.js";
import { modelPicker, models, noKeyNote } from "../parts/models.js";
import { agents, avatar, picked } from "../parts/agents.js";
import { icon } from "../parts/icons.js";
import { fact, idWithCopy, pageTitle, share, sideCard, strip } from "../parts/activity.js";


// A card that opens its page when clicked anywhere but its own buttons.
const opens = (hash) => (event) => { if (!event.target.closest("a, button")) location.hash = hash; };

const FOLDER = "~/Documents/new_folder";
const SKILLS = "~/Documents/new_folder_skills";
const COMMANDS = "~/Documents/new_folder_commands";
const READING = ["list_files", "find_files", "read_file", "search_files", "search_index"];
// What a member's agents may do: remembering and the time always, and what an
// admin granted.
function memberAbilities(g) {
  const keys = ["memory", "time"];
  const folders = (g.read || []).length + (g.write || []).length;
  if (folders) keys.push("read", "git", "skills");
  if ((g.write || []).length) keys.push("write", "organize");
  if ((g.hosts || []).length) keys.push("web", "post");
  if ((g.commands || []).length) keys.push("command");
  if (g.notify) keys.push("notify");
  return keys;
}
const ORGANIZING = ["make_folder", "move_file", "trash_file"];

// What an agent can be allowed to do, in plain words.
const ABILITIES = [
  { key: "read", label: "Read files", hint: "List, read and search", tools: READING, own: READING, on: true },
  { key: "write", label: "Create and edit files", hint: "Asks you first", tools: [...READING, "write_file", "edit_file"], own: ["write_file", "edit_file"], on: true },
  { key: "organize", label: "Organize files", hint: "Move or Trash, asks first", tools: [...READING, ...ORGANIZING], own: ORGANIZING },
  { key: "memory", label: "Remember things", hint: "Between runs", tools: ["recall", "recall_runs", "remember"], on: true },
  { key: "web", label: "Read web pages", hint: "Asks you first", tools: ["web_fetch"] },
  { key: "post", label: "Send data to web sites", hint: "Asks you first", tools: ["http_request"] },
  { key: "git", label: "See git history", hint: "Commits and changes", tools: ["git_log", "git_show"] },
  { key: "command", label: "Run a command", hint: "Asks you first", tools: ["run_command"] },
  { key: "skills", label: "Use skills", hint: "Your instructions", tools: ["load_skill"] },
  { key: "apple", label: "Reminders & Calendar", hint: "Reads them; adds, changes or deletes only after asking", tools: ["reminders_add", "reminders_list", "calendar_add", "calendar_list", "calendar_update", "calendar_delete", "calendar_free"] },
  { key: "notesmail", label: "Notes & Mail drafts", hint: "Asks first; mail is never sent by itself", tools: ["notes_add", "mail_draft"] },
  { key: "mailsend", label: "Send mail", hint: "Each email is shown to you, exactly, before it is sent", tools: ["mail_send"] },
  { key: "mailread", label: "Read mail", hint: "Your Gmail inbox, found and read, never changed; needs an app password (aether mail check)", tools: ["mail_list", "mail_read"] },
  { key: "machelp", label: "Mac helpers", hint: "Clipboard, open links, speak", tools: ["clipboard_copy", "open_link", "speak"] },
  { key: "code", label: "Run code", hint: "Python in a sandbox: no network, changes nothing", tools: ["run_python"] },
  { key: "notify", label: "Show notifications", hint: "Pops up on your Mac, without asking", tools: ["notify"] },
  { key: "time", label: "Know the date", hint: "And the time", tools: ["current_time"], on: true },
];
const has = (agent, ability) => (ability.own || ability.tools).some((t) => agent.tools.includes(t));
const abilitiesOf = (agent) => ABILITIES.filter((a) => has(agent, a));

// Sites often answer on "www." too, which counts as a separate site.
const withWww = (hosts) => [...new Set(hosts.flatMap((h) => (h.startsWith("www.") ? [h] : [h, "www." + h])))];

// agentForm creates an agent, or a new version of an existing one.
function agentForm(existing, grants, choices) {
  const old = existing || {};
  const g = grants || {};
  const name = filled(textBox("name"), old.name || "assistant");
  if (existing) name.readOnly = true;
  const model = modelPicker(choices, old.model);
  model.setAttribute("aria-label", "Model");
  // A member's agents may do only what an admin granted.
  const member = isMember();
  const mine = memberAbilities(g);
  const offered = ABILITIES.filter((a) => !member || mine.includes(a.key));
  const boxes = {};
  for (const ability of ABILITIES) {
    const allowed = !member || mine.includes(ability.key);
    boxes[ability.key] = el("input", { type: "checkbox", checked: allowed && (existing ? has(old, ability) : !!ability.on) });
  }
  // A member's fields start from what was granted.
  const grantedFolder = (g.write || [])[0] || (g.read || [])[0];
  const reads = old.allowed_paths || [], writes = old.write_paths || [];
  const folder = filled(area(2), existing ? (reads.length ? reads : writes).join("\n") || FOLDER : member && grantedFolder ? grantedFolder : FOLDER);
  const hosts = filled(area(2), (old.allowed_hosts || (member ? g.hosts || [] : ["example.com"])).join("\n"));
  const commands = filled(area(2), old.commands ? old.commands.map((c) => c.name + " = " + c.argv.join(" ")).join("\n")
    : member ? (g.commands || []).map((c) => c.name + " = " + c.argv.join(" ")).join("\n") : "count-words = /bin/sh count.sh");
  const commandDir = filled(textBox(""), old.command_dir || COMMANDS);
  const skills = filled(textBox(""), old.skills_dir || SKILLS);
  const instructions = filled(area(3), existing ? old.instructions : "Use your tools to answer. Search the files before saying you do not know.");
  const writeFolder = filled(area(2, "Leave empty to use the folder above"),
    existing && reads.length && writes.join() !== reads.join() ? writes.join("\n") : "");
  const mcp = filled(area(2, "server/tool, one per line"), (old.mcp || []).map((t) => t.server + "/" + t.tool).join("\n"));

  // A setting shows only when something ticked needs it.
  const settings = [
    [field("Folder it works in", folder), ["read", "write", "organize", "git"]],
    [field("Web sites it may use, one per line", hosts), ["web", "post"]],
    [field("Commands, as name = program arguments", commands), ["command"]],
    [field("Folder the commands run in", commandDir), ["command"]],
    [field("Skills folder", skills), ["skills"]],
  ];
  const show = () => {
    for (const [node, keys] of settings) node.hidden = !keys.some((k) => boxes[k].checked);
  };
  for (const box of Object.values(boxes)) box.addEventListener("change", show);
  show();

  const notice = el("span", { class: "notice" });
  const save = button(existing ? "Save changes" : "Create agent", { class: "primary" });
  act(save, async () => {
    notice.replaceChildren();
    notice.className = "notice";
    const on = (key) => boxes[key].checked;
    const tools = new Set();
    for (const ability of ABILITIES.filter((a) => on(a.key))) {
      // An ability left as it was keeps exactly the tools it had.
      const kept = existing && has(old, ability) ? ability.tools.filter((t) => old.tools.includes(t)) : ability.tools;
      kept.forEach((t) => tools.add(t));
    }
    const folders = lines(folder.value);
    const changes = lines(writeFolder.value).length ? lines(writeFolder.value) : folders;
    const changing = on("write") || on("organize");
    const reading = tools.has("read_file") || READING.some((t) => tools.has(t)) || on("git");
    try {
      const agent = await api("PUT", "/v1/agents", {
        name: name.value.trim(), model: model.value, instructions: instructions.value, tools: [...tools],
        // Editing a file requires being able to read it.
        allowed_paths: reading ? [...new Set([...folders, ...(changing ? changes : [])])] : [],
        write_paths: changing ? changes : [],
        allowed_hosts: on("web") || on("post") ? (existing && old.allowed_hosts ? lines(hosts.value) : withWww(lines(hosts.value))) : [],
        commands: !on("command") ? [] : lines(commands.value).map((line) => {
          const at = line.indexOf("=");
          return { name: line.slice(0, at).trim(), argv: line.slice(at + 1).trim().split(/\s+/) };
        }),
        command_dir: on("command") ? commandDir.value.trim() : "",
        skills_dir: on("skills") ? skills.value.trim() : "",
        mcp_tools: lines(mcp.value),
      });
      // A new agent opens in a chat, ready to talk to; an edited one shows
      // its page, with the new version.
      picked.agent = agent.id;
      forget(detail);
      location.hash = existing ? "agents/" + agent.id : "chat";
    } catch (error) {
      notice.className = "notice error";
      notice.textContent = error.message;
    }
  });

  return el("div", { class: "card" },
    el("div", { class: "two" }, field("Name", name), field("Model", model)), noKeyNote(choices),
    el("label", {}, "What it can do"),
    el("div", { class: "abilities" }, offered.map((a) =>
      el("label", { class: "ability" }, boxes[a.key], el("span", {}, a.label, el("span", {}, a.hint))))),
    member && el("p", { class: "muted" }, offered.length > 2
      ? "An admin allowed you: " + [...(g.read || []), ...(g.write || [])].concat(g.hosts || []).concat((g.commands || []).map((c) => c.name)).join(", ") + "."
      : "Your agents can remember things and tell the time. An admin can allow folders, web sites, and commands."),
    settings.map(([node]) => node),
    folding("agent-more", { class: "more" }, "More options",
      field("Instructions", instructions),
      (!member || (g.write || []).length > 0) && field("Folders it may change, if different", writeFolder),
      !member && field("MCP tools", mcp)),
    el("div", { class: "actions" }, save, el("a", { class: "button", href: "#agents" }, "Cancel"), notice));
}

// What an agent has done in the last 30 days, under its card.
// What an agent's version changed from the one before it.
const AGENT_FIELDS = [["model", "model"], ["instructions", "instructions"], ["tools", "tools"], ["allowed_paths", "folders it reads"],
  ["write_paths", "folders it changes"], ["allowed_hosts", "web sites"], ["commands", "commands"], ["command_dir", "command folder"],
  ["skills_dir", "skills"], ["python_tools", "Python tools"], ["mcp_servers", "MCP servers"]];
function agentChanges(before, after) {
  if (!before) return ["The first version."];
  const same = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);
  const changed = AGENT_FIELDS.filter(([key]) => !same(before[key], after[key])).map(([, words]) => words);
  return changed.length ? ["Changed " + changed.join(", ")] : ["No change."];
}

function usage(s) {
  if (!s) return el("div", { class: "usage" }, el("span", { class: "muted" }, "No runs in the last 30 days"));
  return el("div", { class: "usage" }, strip(s.recent),
    el("span", { class: "muted" }, s.runs + (s.runs === 1 ? " run" : " runs") + " · " + share(s.done, s.failed) + " done · last " + ago(s.last_at)));
}

function agentCard(agent, stats) {
  return el("div", { class: "card agentcard link", onclick: opens("agents/" + agent.id) },
    el("div", { class: "agenthead" }, avatar(agent.name),
      el("div", {}, el("h2", {}, agent.name), el("div", { class: "muted" }, modelName(agent.model)))),
    el("p", { class: "about" }, agent.instructions || "No instructions: it follows the task it is given."),
    el("div", {}, abilitiesOf(agent).map((a) => el("span", { class: "chip" }, a.label)),
      agent.mcp && el("span", { class: "chip" }, "MCP"),
      agent.python_tools && agent.python_tools.length ? el("span", { class: "chip" }, "Python tools") : null),
    usage(stats),
    el("div", { class: "actions" },
      act(button([icon("ask", 14), " Chat"], { class: "primary" }), async () => { picked.agent = agent.id; location.hash = "chat"; }),
      el("a", { class: "button quiet", href: "#agents/" + agent.id }, "Details")));
}

export async function showAgents(id) {
  const all = await agents();
  if (id === "new" || id.startsWith("edit-")) {
    const target = all.find((a) => "edit-" + a.id === id);
    const [grants, choices] = await Promise.all([isMember() ? api("GET", "/v1/me").then((r) => r.grants) : null, models()]);
    // Built once, so that typing is never lost.
    return draw(detail, "form", () => el("div", { class: "page" },
      heading(target ? "Edit " + target.name : "New agent"),
      canBuild() ? agentForm(target, grants, choices) : empty("Not allowed here", "Open the page with ./scripts/start.sh to create agents.")));
  }

  const agent = all.find((a) => a.id === id);
  const stats = await api("GET", "/v1/stats");
  const statsOf = (agentId) => stats.agents.find((s) => s.agent_id === agentId);
  if (!agent) {
    return draw(detail, ["grid", all.map((a) => a.id), stats.agents], () => el("div", { class: "page broad" },
      pageTitle("agent", "agent", "Agents", [fact(all.length, all.length === 1 ? "agent" : "agents"),
        fact(stats.agents.reduce((n, s) => n + s.runs, 0), "runs in 30 days"), "Anything that changes something asks you first"],
        canBuild() && el("a", { class: "button primary", href: "#agents/new" }, icon("plus", 15), "New agent")),
      all.length ? el("div", { class: "grid" }, all.map((a) => agentCard(a, statsOf(a.id))))
        : el("div", { class: "empty" }, el("div", { class: "art" }, icon("agent", 26)),
            el("h2", {}, "No agents yet"), el("p", {}, "Create one and choose what it may do."),
            el("div", { class: "actions" }, el("a", { class: "button primary", href: "#agents/new" }, "Create an agent")))));
  }

  const memories = (await api("GET", "/v1/agents/" + enc(id) + "/memories")).memories;
  const versions = (await api("GET", "/v1/agents/" + enc(id) + "/versions")).agents;
  // Runs of every version, each marked with the version it ran.
  const versionOf = new Map(versions.map((v) => [v.id, v.version]));
  const mine = (await api("GET", "/v1/executions?summary=true")).executions.filter((x) => versionOf.has(x.agent_id)).slice(0, 10);
  const s = statsOf(id);
  draw(detail, [agent, memories, mine.map((x) => [x.id, x.state]), s, versions.map((v) => v.id)], () => {
    const grant = (title, values) => values && values.length ? [el("h3", {}, title), el("pre", {}, values.join("\n"))] : [];
    const custom = agent.python_tools && agent.python_tools.length;
    return el("div", { class: "page broad" },
      el("a", { class: "backlink", href: "#agents" }, icon("back", 14), "All agents"),
      el("div", { class: "pagehead" }, avatar(agent.name),
        el("div", { class: "words" }, el("h1", {}, agent.name),
          el("div", { class: "sub" }, modelName(agent.model), " · ", abilitiesOf(agent).map((x) => x.label).join(", ") || "Answers only")),
        el("span", { class: "grow" }),
        act(button([icon("ask", 14), " Chat"], { class: "primary" }), async () => { picked.agent = agent.id; location.hash = "chat"; }),
        canBuild() && !custom ? el("a", { class: "button", href: "#agents/edit-" + agent.id }, "Edit") : null),
      el("div", { class: "runlayout" },
        el("div", { class: "col" },
          el("section", { class: "card" },
            el("div", { class: "cardhead" }, el("h2", {}, "What it does")),
            custom ? el("p", { class: "muted" }, "This agent has Python tools. Change it in its script.") : null,
            el("p", { class: "about" + (agent.instructions ? "" : " muted") }, agent.instructions || "No instructions: it follows the task it is given."),
            (agent.tools || []).length > 0 && [el("h3", {}, "Tools"),
              el("div", {}, agent.tools.map((t) => el("span", { class: "chip", title: t }, toolWords(t))))],
            grant("May read", agent.allowed_paths),
            grant("May change, with approval", agent.write_paths),
            grant("Web sites", agent.allowed_hosts),
            grant("Commands", (agent.commands || []).map((c) => c.name + ": " + c.argv.join(" "))),
            grant("Skills folder", agent.skills_dir ? [agent.skills_dir] : [])),
          el("section", { class: "card flush" }, el("div", { class: "cardhead" }, el("h2", {}, "Recent runs"), s && strip(s.recent)),
            mine.length ? el("div", { class: "rows" }, mine.map((x) => el("a", { class: "row", href: "#runs/" + x.id, title: x.id },
              el("span", { class: "what" }, el("span", { class: "title" }, x.input)),
              versionOf.get(x.agent_id) !== agent.version && el("span", { class: "chip" }, "v" + (versionOf.get(x.agent_id) || x.agent_version)),
              pill(x.state), el("span", { class: "when" }, ago(x.created_at)))))
              : el("p", { class: "muted pad" }, "No runs yet. ", el("a", { href: "#chat" }, "Chat with it"), ".")),
          memories.length > 0 && el("section", { class: "card" }, el("div", { class: "cardhead" }, el("h2", {}, "What it remembers"),
            el("span", { class: "muted" }, memories.length === 1 ? "1 thing" : memories.length + " things")),
            el("ul", { class: "memories" }, memories.map((m) => el("li", {}, m.text)))),
          el("section", { class: "card flush" }, el("div", { class: "cardhead" }, el("h2", {}, "Versions"),
            el("span", { class: "muted" }, "Each save makes a new version; runs keep the one they used")),
            el("table", { class: "data" },
              el("thead", {}, el("tr", {}, el("th", {}, "Version"), el("th", {}, "Saved"), el("th", {}, "What changed"))),
              el("tbody", {}, versions.map((v, i) => el("tr", { title: v.id },
                el("td", {}, el("strong", {}, "v" + v.version), v.id === agent.id && el("span", { class: "chip current" }, "current")),
                el("td", { title: new Date(v.created_at).toLocaleString() }, ago(v.created_at)),
                el("td", {}, el("ul", { class: "changes" }, agentChanges(versions[i + 1], v).map((line) => el("li", {}, line)))))))))),
        el("div", { class: "col" },
          sideCard("Details", [
            ["Model", modelName(agent.model)],
            ["Version", String(agent.version)],
            ["Runs, 30 days", s ? String(s.runs) : "0"],
            ["Succeeded", s ? share(s.done, s.failed) : "–"],
            ["Remembers", memories.length === 1 ? "1 thing" : memories.length + " things"],
            ["ID", idWithCopy(agent.id)],
          ]),
          canBuild() && act(button("Remove this agent", { class: "danger quietdanger" }), async () => {
            if (!window.confirm("Remove the agent " + agent.name + "? Its memory is deleted; past runs are kept.")) return;
            await api("DELETE", "/v1/agents/" + enc(agent.id));
            location.hash = "agents";
          }))));
  });
}
