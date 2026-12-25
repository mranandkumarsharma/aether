"""Drives every screen of the web page in Chrome against throwaway daemons.

It uses the test models, so it needs no API key and makes no model calls. Each
section starts its own daemon and its own Chrome, and makes what it needs
through the API, so any section can run alone. Run:

    uv run --no-project --python 3.12 --with playwright==1.66.0 python tests/browser/page_test.py [--list] [section ...]

A section is picked by its number or by part of its name: `page_test.py 7 chat`.
With none named, every section runs.
"""

import json
import os
import pathlib
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import traceback
import urllib.error
import urllib.request

from playwright.sync_api import expect, sync_playwright

ROOT = pathlib.Path(__file__).resolve().parents[2]

# Agents with test models, so that runs need no network. A function of the
# work folder, which some of them may read or change.
AGENTS = {
    "assistant": lambda work: {"model": "fake:echo", "tools": ["read_file"], "allowed_paths": [work]},
    "writer": lambda work: {"model": "fake:call-write_file", "tools": ["write_file"], "write_paths": [work]},
    "echoer": lambda work: {"model": "fake:echo", "tools": []},
    "typist": lambda work: {"model": "fake:stream-4s", "tools": []},
    "rememberer": lambda work: {"model": "fake:recall", "tools": []},
    "noter": lambda work: {"model": "fake:call-remember", "tools": ["remember"]},
    # Reads the sites of the research digest; under test no page is read.
    "reader": lambda work: {"model": "fake:echo", "tools": ["web_fetch"],
                            "allowed_hosts": ["github.com", "arxiv.org", "news.ycombinator.com"]},
    # The Mac's apps; under test the daemon runs none of them.
    "helper": lambda work: {"model": "fake:echo", "tools": ["reminders_add", "reminders_list", "calendar_add", "calendar_list",
                                                           "calendar_free", "mail_list", "notes_add", "mail_draft", "clipboard_copy", "open_link", "speak", "notify"]},
}

SECTIONS = []


def section(name):
    def add(fn):
        SECTIONS.append((name, fn))
        return fn
    return add


class Test:
    """What a section works with: the page, its addresses, and helpers."""

    def __init__(self, page, url, work):
        self.page, self.url, self.work = page, url, work
        self.base = url.split("#")[0]

    def call(self, method, path, body=None):
        """Calls the API with the page's session."""
        return self.page.evaluate("""async ([method, path, body]) => {
            const r = await fetch(path, { method, body: body === null ? undefined : JSON.stringify(body),
                headers: { "Content-Type": "application/json", Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } });
            if (!r.ok) throw new Error(method + " " + path + ": " + r.status + " " + await r.text());
            return r.status === 204 ? null : r.json();
        }""", [method, path, body])

    def api(self, path):
        return self.call("GET", path)

    def agents(self, *names):
        for name in names:
            self.call("PUT", "/v1/agents", {"name": name, "instructions": "x", **AGENTS[name](self.work)})

    def run(self, agent, text):
        """Starts a run on its own, as the API or the command line would, and opens its page."""
        found = next(a for a in self.api("/v1/agents")["agents"] if a["name"] == agent)
        made = self.call("POST", "/v1/agents/" + found["id"] + "/executions", {"input": text})
        self.page.goto(self.base + "#runs/" + made["id"])

    def chat_recall(self, *messages):
        """Starts a chat with rememberer, which repeats every message so far."""
        page = self.page
        page.goto(self.base + "#chat")
        expect(page.get_by_role("heading", name="What can I help with?")).to_be_visible()
        pick = page.get_by_label("Agent to chat with")
        pick.select_option(pick.locator("option", has_text="rememberer").get_attribute("value"))
        for i, text in enumerate(messages):
            page.get_by_label("Message").fill(text)
            page.keyboard.press("Enter")
            expect(page.locator(".msg.theirs .bubble").last).to_have_text("heard: " + " | ".join(messages[:i + 1]))

    def note(self):
        """The file the tool steps read."""
        pathlib.Path(self.work, "note.txt").write_text("from the page")

    def tooled(self):
        """A workflow that reads the note with a tool step and passes it on."""
        self.call("PUT", "/v1/workflows", {"name": "tooled", "steps": [
            {"id": "task1", "type": "agent", "agent": "echoer", "input": "warm up"},
            {"id": "tool1", "type": "tool", "agent": "assistant", "tool": "read_file", "arguments": {"path": "work/note.txt"}},
            {"id": "task2", "type": "agent", "agent": "echoer", "input": "it says: {{steps.tool1.output}}"}]})

    def accounts(self):
        """An admin, ana, and a member, bo."""
        self.call("POST", "/v1/users", {"name": "ana", "password": "ana has a long password", "role": "admin"})
        self.call("POST", "/v1/users", {"name": "bo", "password": "bo has a long password", "role": "member"})

    def add_step(self, key, lane="Steps", at=-1):
        """Opens a + on the canvas, in the lane with that name, and picks a kind of step."""
        page = self.page
        shown = page.locator(".inspector").get_attribute("data-selected")
        page.get_by_role("group", name=lane, exact=True).locator(":scope > .slot .plus").nth(at).click()
        page.locator(f'.picker-pop .option[data-key="{key}"]').click()
        # The new step's settings replace what was shown before.
        expect(page.locator(".inspector")).not_to_have_attribute("data-selected", shown)

    def run_it(self, text):
        """Opens the workflow's own settings, where it is run, and runs it."""
        page = self.page
        page.get_by_role("button", name="Run", exact=True).click()
        page.get_by_placeholder("Input for this run").fill(text)
        page.get_by_role("button", name="Run workflow").click()


@section("signed in; empty Home screen")
def section_1(t):
    page = t.page
    # The page opens on Home, which with no agents asks for one.
    expect(page).to_have_url(re.compile(r"#home$"))
    expect(page.get_by_role("heading", name="No agents yet")).to_be_visible()


@section("created an agent with the form; a chat with it is ready")
def section_2(t):
    page, work = t.page, t.work

    # Create an agent with the form, then edit it.
    page.get_by_role("link", name="Create an agent").click()
    # Only models with a key can be chosen; under test that is the stand-in.
    model = page.get_by_label("Model", exact=True)
    expect(model.locator("option:checked")).to_have_text("Test · echo")
    expect(model.locator("option", has_text="Groq")).to_be_disabled()
    expect(model.locator("option", has_text="Groq")).to_contain_text("no key")
    page.locator(".field:has-text('Folder it works in') textarea").fill(work)
    page.get_by_text("Read web pages").click()
    expect(page.get_by_text("Web sites it may use")).to_be_visible()
    page.get_by_text("Read web pages").click()
    expect(page.get_by_text("Web sites it may use")).to_be_hidden()
    page.get_by_role("button", name="Create agent").click()
    expect(page.get_by_role("heading", name="What can I help with?")).to_be_visible()
    expect(page.get_by_label("Agent to chat with").locator("option:checked")).to_contain_text("assistant")


@section("agent details, edit, and its versions")
def section_3(t):
    t.agents("assistant")
    page, base = t.page, t.base
    page.goto(base + "#agents")
    page.get_by_role("link", name="Details").first.click()
    expect(page.get_by_role("heading", name="May read")).to_be_visible()
    page.get_by_role("link", name="Edit", exact=True).click()
    page.get_by_text("More options").click()
    page.locator(".field:has-text('Instructions') textarea").fill("Be brief.")
    page.get_by_role("button", name="Save changes").click()
    # The edit is a new version; the agent's page lists both.
    expect(page.locator("table.data tr", has_text="current")).to_contain_text("v2")
    expect(page.locator("table.data tbody tr")).to_have_count(2)
    # An argument with spaces is one argument still after an edit.
    argv = ["/bin/sh", "-c", "echo \"hi there\" 'and' C:\\new", "", "-v"]
    runner = t.call("PUT", "/v1/agents", {"name": "runner", "model": "fake:echo", "instructions": "x", "tools": ["run_command"],
                                          "commands": [{"name": "greet", "argv": argv}], "command_dir": t.work})
    t.run("runner", "an early task")
    expect(page.locator(".pagehead .pill")).to_have_text("Done")
    t.agents("echoer")
    echoer = next(a["id"] for a in t.api("/v1/agents")["agents"] if a["name"] == "echoer")
    for _ in range(51):
        t.call("POST", "/v1/agents/" + echoer + "/executions", {"input": "later"})
    page.goto(base + "#agents/" + runner["id"])
    expect(page.locator(".rows .row", has_text="an early task")).to_be_visible()
    # "More options" stays open, as it was left above.
    page.goto(base + "#agents/edit-" + runner["id"])
    page.locator(".field:has-text('Instructions') textarea").fill("Be brief.")
    page.get_by_role("button", name="Save changes").click()
    expect(page.locator("table.data tr", has_text="current")).to_contain_text("Changed instructions")
    now = next(a for a in t.api("/v1/agents")["agents"] if a["name"] == "runner")
    assert now["commands"] == [{"name": "greet", "argv": argv}], now["commands"]
    # A line that is not a command says so, and nothing is saved.
    page.goto(base + "#agents/edit-" + now["id"])
    page.locator(".field:has-text('Commands, as name') textarea").fill("greet /bin/echo")
    page.get_by_role("button", name="Save changes").click()
    expect(page.locator(".notice.error")).to_contain_text("name = program")


@section("a run, formatted answer, events; HTML stays text")
def section_4(t):
    t.agents("echoer")
    page, run = t.page, t.run
    run("echoer", "hi\n\n## Title\n\n- **bold** and `code`\n\n| a | b |\n|---|---|\n| 1 | <img src=x> |")
    expect(page.locator(".md strong")).to_have_text("bold")
    expect(page.locator(".md table td").nth(1)).to_have_text("<img src=x>")
    assert page.locator("#detail img").count() == 0
    page.get_by_text("Technical details").click()
    expect(page.locator("table.events tr").first).to_be_visible()
    # Items keep counting when text, blank lines or bullets stand between them.
    run("echoer", "list\n\n1. one\n   its quote\n\n2. two\n   - inner\n\n3. three\n\nafter\n\n4. four\n- dash")
    expect(page.locator(".md ol")).to_have_count(2)
    assert page.locator(".md ol > li:not(.sub)").evaluate_all("list => list.map((li) => [li.value, li.innerText])") == \
        [[1, "one\nits quote"], [2, "two"], [3, "three"], [4, "four"]]
    expect(page.locator(".md ol li.sub")).to_have_text("inner")
    expect(page.locator(".md ul li")).to_have_text("dash")
    expect(page.locator(".md p", has_text="after")).to_have_count(1)


@section("a chat remembers earlier turns and has settings of its own")
def section_5(t):
    t.agents("rememberer")
    page, base = t.page, t.base
    # Chat: talk with an agent turn by turn. It hears what was said
    # before, and the sliders change this chat only.
    page.goto(base + "#chat")
    expect(page.get_by_role("heading", name="What can I help with?")).to_be_visible()
    pick = page.get_by_label("Agent to chat with")
    pick.select_option(pick.locator("option", has_text="rememberer").get_attribute("value"))
    page.get_by_label("Message").fill("my name is Ana")
    page.keyboard.press("Enter")
    expect(page.locator(".msg.theirs .bubble").last).to_have_text("heard: my name is Ana")
    page.get_by_label("Message").fill("what is my name?")
    page.keyboard.press("Enter")
    expect(page.locator(".msg.theirs .bubble").last).to_have_text("heard: my name is Ana | what is my name?")
    expect(page.locator("#list .item.on")).to_contain_text("my name is Ana")
    page.get_by_role("button", name="Customise this chat").click()
    page.get_by_label("Instructions for this chat").fill("Answer in French.")
    page.get_by_role("button", name="Save").click()
    expect(page.locator(".chathead .chip")).to_have_text("custom instructions")
    # The model is shown, fixed: it cannot be changed, here or through the API.
    expect(page.get_by_label("Model for this chat")).to_have_count(0)
    expect(page.locator(".fixedmodel")).to_contain_text("test:recall")
    refused = page.evaluate("""async () => {
        const id = location.hash.split("/")[1];
        const r = await fetch("/v1/chats/" + id, { method: "PATCH", body: JSON.stringify({ model: "fake:echo" }),
            headers: { "Content-Type": "application/json", Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } });
        return r.status;
    }""")
    assert refused == 409, refused

    # A new chat may start with a model other than the agent's, and keeps it.
    # A test model that repeats its instructions shows the chat's own notes
    # reach it; no real model is ever asked.
    page.get_by_role("link", name="New chat").click()
    expect(page.get_by_role("heading", name="What can I help with?")).to_be_visible()
    pick = page.get_by_label("Agent to chat with")
    pick.select_option(pick.locator("option", has_text="rememberer").get_attribute("value"))
    # One picker names the agent, the other the model, with the agent's own
    # named as its default.
    expect(pick.locator("option:checked")).to_have_text("rememberer")
    expect(page.get_by_label("Model for this chat").locator('option[value=""]')).to_have_text(re.compile(r"\(rememberer's default\)$"))
    page.get_by_label("Model for this chat").select_option(label="Test · instructions")
    page.get_by_label("Message").fill("bonjour")
    page.keyboard.press("Enter")
    expect(page.locator(".msg.theirs .bubble").last).to_have_text("x")
    expect(page.locator(".chathead .sub")).to_contain_text("test:instructions")
    page.get_by_role("button", name="Customise this chat").click()
    page.get_by_label("Instructions for this chat").fill("Answer in French.")
    page.get_by_role("button", name="Save").click()
    page.get_by_label("Message").fill("encore")
    page.keyboard.press("Enter")
    expect(page.locator(".msg.theirs .bubble").last).to_contain_text("Answer in French.")

@section("a chat turn asks for approval in the chat")
def section_6(t):
    t.agents("noter")
    page, base = t.page, t.base
    # A turn that needs approval asks in the chat, and goes on once approved.
    page.goto(base + "#chat")
    pick = page.get_by_label("Agent to chat with")
    pick.select_option(pick.locator("option", has_text="noter").get_attribute("value"))
    page.get_by_label("Message").fill('{"fact": "the user is Ana"}')
    page.keyboard.press("Enter")
    expect(page.get_by_role("heading", name=re.compile(r"^Allow this\?"))).to_be_visible()
    expect(page.locator(".card.attention pre")).to_contain_text("the user is Ana")
    # Approve works only after it has been on screen for a moment.
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="Approve").click()
    expect(page.locator(".msg.theirs .bubble").last).to_be_visible()
    expect(page.get_by_role("button", name="Approve")).to_have_count(0)
    # Deleting the chat offers to forget what it saved; the test says yes.
    noter = next(a for a in t.api("/v1/agents")["agents"] if a["name"] == "noter")
    memories = lambda: t.api("/v1/agents/" + noter["id"] + "/memories")["memories"]
    assert [m["text"] for m in memories()] == ["the user is Ana"], memories()
    asked = []
    page.on("dialog", lambda d: asked.append(d.message))
    page.get_by_role("button", name="Delete this chat").click()
    expect(page.get_by_role("heading", name="What can I help with?")).to_be_visible()
    expect(page.locator("#list .item")).to_have_count(0)
    assert len(asked) == 2 and "the user is Ana" in asked[1], asked
    assert memories() == [], memories()


@section("History: one timeline, one search, a chip for each kind")
def section_7(t):
    t.agents("rememberer", "echoer")
    t.chat_recall("my name is Ana", "what is my name?")
    t.run("echoer", "a run on its own")
    page, base = t.page, t.base
    # History is one timeline of chats, workflow runs, and runs on their own.
    # One box searches it all, inside every message.
    page.goto(base + "#runs")
    expect(page.get_by_role("heading", name="History")).to_be_visible()
    # All of it in one timeline, the chat and the run on its own alike.
    expect(page.locator(".kchip.on")).to_contain_text("All")
    rows = page.locator(".timeline a.hrow")
    expect(rows).to_have_count(2)
    expect(rows.filter(has_text="my name is Ana")).to_have_attribute("data-kind", "chat")
    expect(rows.filter(has_text="a run on its own")).to_have_attribute("data-kind", "direct")
    page.get_by_label("Search history").fill("what is my")
    expect(rows).to_have_count(1)
    expect(rows.first.locator(".snippet")).to_contain_text("what is my name")
    page.get_by_label("Search history").fill("zzz-no-chat-has-this")
    expect(page.get_by_text("Nothing in your history has that.")).to_be_visible()
    page.get_by_label("Search history").fill("what is my")
    rows.first.click()
    expect(page.locator(".chathead h1")).to_contain_text("my name is Ana")
    # A chip keeps one kind; its address can be linked to.
    page.goto(base + "#runs")
    page.get_by_label("Search history").fill("")
    page.locator(".kchip", has_text="Single runs").click()
    expect(page).to_have_url(re.compile(r"#runs/direct$"))
    expect(rows).to_have_count(1)
    expect(rows.first).to_have_attribute("href", re.compile(r"^#runs/exec_"))
    expect(page.locator(".timeline")).not_to_contain_text("my name is Ana")


@section("a chat can be archived, brought back, and deleted")
def section_8(t):
    t.agents("rememberer")
    t.chat_recall("my name is Ana")
    page, base = t.page, t.base
    # A chat can be archived, found again in History, brought back, and
    # deleted with its messages.
    page.goto(base + "#chat")
    expect(page.get_by_role("heading", name="What can I help with?")).to_be_visible()
    pick = page.get_by_label("Agent to chat with")
    pick.select_option(pick.locator("option", has_text="rememberer").get_attribute("value"))
    page.get_by_label("Message").fill("a chat to put away")
    page.keyboard.press("Enter")
    expect(page.locator(".msg.theirs .bubble").last).to_have_text("heard: a chat to put away")
    page.get_by_role("button", name="Archive this chat").click()
    expect(page.locator(".chathead .chip", has_text="archived")).to_be_visible()
    expect(page.locator("#list .item", has_text="a chat to put away")).to_have_count(0)
    page.goto(base + "#runs/chats")
    expect(page.get_by_role("heading", name="History")).to_be_visible()
    page.get_by_label("Search history").fill("")
    rows = page.locator(".timeline a.hrow")
    expect(rows.filter(has_text="my name is Ana")).to_have_count(1)
    expect(rows.filter(has_text="a chat to put away")).to_have_count(0)
    page.get_by_role("button", name="Archived").click()
    expect(rows).to_have_count(1)
    expect(rows.first).to_contain_text("a chat to put away")
    rows.first.click()
    expect(page.locator(".chathead h1")).to_contain_text("a chat to put away")
    page.get_by_role("button", name="Unarchive this chat").click()
    expect(page.locator("#list .item", has_text="a chat to put away")).to_have_count(1)
    page.get_by_role("button", name="Delete this chat").click()
    expect(page.get_by_role("heading", name="What can I help with?")).to_be_visible()
    expect(page.locator("#list .item", has_text="a chat to put away")).to_have_count(0)
    expect(page.locator("#list .item", has_text="my name is Ana")).to_have_count(1)
    page.goto(base + "#runs/chats")
    expect(page.get_by_text("No archived chats.")).to_be_visible()
    page.get_by_role("button", name="Archived").click()
    expect(rows.filter(has_text="my name is Ana")).to_have_count(1)


@section("the answer appears as it is written")
def section_9(t):
    t.agents("typist")
    page, run = t.page, t.run
    # An answer appears while it is still being written.
    run("typist", "one two three four five six seven eight")
    answer = page.locator("#partial .md")
    expect(answer).to_contain_text("one")
    assert "eight" not in answer.inner_text()
    expect(page.locator(".pagehead .pill")).to_have_text("Thinking")
    expect(page.locator(".pagehead .pill")).to_have_text("Done", timeout=15000)
    expect(page.locator(".md")).to_have_text("echo: one two three four five six seven eight")
    expect(page.locator("#partial")).to_have_count(0)


@section("approval, file written, tool details")
def section_10(t):
    t.agents("writer")
    page, work, run = t.page, t.work, t.run
    run("writer", json.dumps({"path": "work/note.txt", "content": "from the page"}))
    expect(page.get_by_text("Allow this? Write a file")).to_be_visible()
    # Buttons that answer a question work only after a moment on screen.
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="Approve").click()
    expect(page.locator(".pagehead .pill")).to_have_text("Done")
    assert open(work + "/note.txt").read() == "from the page"
    page.locator("details.tool summary").click()
    expect(page.locator("details.tool pre")).to_contain_text("Request:")



@section("Needs you gathers what waits, and approves it in place")
def needs_you(t):
    t.agents("writer", "echoer")
    page, base, work = t.page, t.base, t.work
    t.run("writer", json.dumps({"path": "work/inbox.txt", "content": "approved from Needs you"}))
    expect(page.get_by_text("Allow this? Write a file")).to_be_visible()
    count = page.locator('#nav a[href="#inbox"] .count')
    expect(count).to_have_text("1")
    page.get_by_role("link", name=re.compile(r"^Needs you")).click()
    expect(page.get_by_role("heading", name="Needs you", exact=True)).to_be_visible()
    # A workflow's question is answered here too.
    t.call("PUT", "/v1/workflows", {"name": "asker", "steps": [
        {"id": "ask1", "type": "ask", "message": "Ship it?", "options": ["yes", "no"], "name": "answer"},
        {"id": "task1", "type": "agent", "agent": "writer", "input": "{\"path\": \"work/{{vars.answer}}.txt\", \"content\": \"x\"}"}]})
    flow = t.api("/v1/workflows")["workflows"][0]
    asker = t.call("POST", "/v1/workflows/" + flow["id"] + "/runs", {"input": "go"})
    expect(count).to_have_text("2")
    expect(page).to_have_title("(2) Aether")
    # What waits is listed however many runs came after it.
    noise = t.call("PUT", "/v1/workflows", {"name": "noise", "steps": [{"id": "task1", "type": "agent", "agent": "echoer", "input": "x"}]})
    for _ in range(51):
        t.call("POST", "/v1/workflows/" + noise["id"] + "/runs", {"input": "go"})
    assert asker["id"] not in [r["id"] for r in t.api("/v1/workflow-runs")["runs"]]
    page.reload()
    expect(count).to_have_text("2")
    item = page.locator(".inboxitem")
    expect(item).to_have_count(2)
    asked = item.filter(has_text="Workflow asker")
    expect(asked.locator("pre")).to_have_text("Ship it?")
    page.wait_for_timeout(1000)
    asked.get_by_role("button", name="yes", exact=True).click()
    # Its next step, a change, now waits for approval in the same place.
    expect(asked.get_by_text("Allow this? Write a file")).to_be_visible()
    # The run itself is going, but every list says that it is held for you.
    held = t.api("/v1/workflow-runs?workflow=asker")["runs"][0]
    assert (held["state"], held["needs"]) == ("RUNNING", "WAITING_FOR_APPROVAL"), held
    page.goto(base + "#workflows")
    expect(page.locator(".wfrow", has_text="asker").locator(".lastrun .pill")).to_have_text("Needs approval")
    page.goto(base + "#workflows/" + held["id"])
    expect(page.locator(".pagehead .pill")).to_have_text("Needs approval")
    page.goto(base + "#inbox")
    page.wait_for_timeout(1000)
    asked.get_by_role("button", name="Approve").click()
    expect(item).to_have_count(1)
    expect(item).to_contain_text("Run of writer")
    page.wait_for_timeout(1000)
    item.get_by_role("button", name="Approve").click()
    expect(page.get_by_role("heading", name="Nothing needs you")).to_be_visible()
    expect(count).to_be_hidden()
    assert open(work + "/inbox.txt").read() == "approved from Needs you"
    expect(page).to_have_title("Aether")
    assert os.path.exists(work + "/yes.txt")


@section("always allow: a rule lets the next call run, and can be removed")
def always_allow(t):
    t.agents("writer")
    page, base, work = t.page, t.base, t.work
    t.run("writer", json.dumps({"path": "work/first.txt", "content": "one"}))
    card = page.locator(".card.attention")
    expect(card).to_contain_text("Always allow: this, and from now on write a file for writer, for 30 days.")
    page.wait_for_timeout(1000)
    card.get_by_role("button", name="Always allow").click()
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    assert open(work + "/first.txt").read() == "one"
    rules = t.api("/v1/rules")["rules"]
    assert [(r["tool"], r["agent"]) for r in rules] == [("write_file", "writer")], rules
    # The next call runs without asking.
    t.run("writer", json.dumps({"path": "work/second.txt", "content": "two"}))
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    assert open(work + "/second.txt").read() == "two"
    # Needs you lists the rule; removed, the next call asks again.
    page.goto(base + "#inbox")
    listed = page.locator("ul.rules li")
    expect(listed).to_have_count(1)
    expect(listed).to_contain_text("used 1 time")
    listed.get_by_role("button", name="Remove").click()
    expect(listed).to_have_count(0)
    t.run("writer", json.dumps({"path": "work/third.txt", "content": "three"}))
    expect(page.get_by_text("Allow this? Write a file")).to_be_visible()


@section("⌘K goes to an agent or a chat, or searches History or files")
def palette(t):
    t.agents("rememberer", "echoer")
    t.chat_recall("my name is Ana")
    page, base = t.page, t.base
    page.goto(base + "#home")
    box = page.get_by_label("Search Aether")
    rows = page.locator(".pal-row")
    page.keyboard.press("Control+k")
    page.keyboard.type("echo")
    expect(rows.first).to_contain_text("echoer")
    expect(rows.first).to_contain_text("Agent")
    page.keyboard.press("Enter")
    expect(page).to_have_url(re.compile(r"#agents/"))
    expect(box).to_have_count(0)
    # The button in the sidebar opens it too; Escape closes it.
    page.get_by_role("button", name=re.compile(r"^Search")).click()
    expect(box).to_be_focused()
    page.keyboard.press("Escape")
    expect(box).to_have_count(0)
    page.keyboard.press("Control+k")
    page.keyboard.type("Ana")
    expect(rows.filter(has_text="my name is Ana")).to_contain_text("Chat")
    page.keyboard.press("Enter")
    expect(page.locator(".chathead h1")).to_contain_text("my name is Ana")
    # Words nothing is named after search History, or your files.
    page.keyboard.press("Control+k")
    page.keyboard.type("heard")
    expect(rows).to_have_count(2)
    expect(rows.first).to_contain_text("Search History")
    expect(rows.nth(1)).to_contain_text("Search files for “heard”")
    page.keyboard.press("Enter")
    expect(page).to_have_url(re.compile(r"#runs$"))
    expect(page.get_by_label("Search history")).to_have_value("heard")
    expect(page.locator(".timeline a.hrow")).to_have_count(1)

@section("quiet when finished or hidden")
def section_11(t):
    t.agents("echoer")
    t.run("echoer", "hi")
    expect(t.page.locator(".pagehead .pill")).to_have_text("Done")
    page = t.page

    # A finished run is read once; with nothing changing the page waits to
    # hear of a change rather than asking again; and a tab that cannot be
    # seen asks for nothing.
    asked = []
    note = lambda request: asked.append(request.url)
    page.on("request", note)
    page.wait_for_timeout(3500)
    assert not [u for u in asked if "/v1/executions/exec_" in u], asked
    page.evaluate('Object.defineProperty(document, "hidden", { configurable: true, get: () => true })')
    page.wait_for_timeout(500)
    asked.clear()
    page.wait_for_timeout(3500)
    assert not asked, asked
    page.evaluate("delete document.hidden")
    page.remove_listener("request", note)


@section("workflow built, run, approved, deleted")
def section_12(t):
    t.agents("echoer")
    page, base, run_it = t.page, t.base, t.run_it
    # Workflows: build one with an approval step, run it, approve.
    page.goto(base + "#workflows")
    page.get_by_role("link", name="Build a workflow").click()
    page.get_by_placeholder("my-workflow").fill("check-flow")
    # A new workflow opens on its first step, an agent step.
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Insert a value").first.select_option(label="workflow input")
    # Steps are added with the + between them, from a menu that can be searched.
    page.get_by_role("group", name="Steps", exact=True).locator(":scope > .slot .plus").last.click()
    page.get_by_placeholder("Search steps").fill("ask for")
    expect(page.locator(".picker-pop .option")).to_have_count(1)
    page.keyboard.press("Enter")
    page.get_by_label("Question for you").fill("Continue? ")
    page.locator(".inspector").get_by_label("Insert a value").select_option(label="answer of task1")
    expect(page.locator(".node.approval .summary")).to_contain_text("Continue?")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    run_it("flow input")
    expect(page.locator(".step.approval pre")).to_contain_text("flow input")
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="Approve").click()
    expect(page.locator(".pagehead .pill")).to_have_text("Done")
    page.get_by_role("link", name="Open the workflow").click()
    page.get_by_role("link", name="Edit", exact=True).click()
    page.get_by_role("button", name="Delete", exact=True).click()
    expect(page.get_by_role("link", name="Build a workflow")).to_be_visible()



@section("every workflow template opens in the builder and saves")
def templates(t):
    t.agents("echoer", "helper", "reader")
    page, base = t.page, t.base
    for i in range(12):
        page.goto(base + "#workflows")
        cards = page.locator(".tcard")
        expect(cards).to_have_count(12)
        cards.nth(i).click()
        expect(page.get_by_text("From the template")).to_be_visible()
        page.get_by_role("button", name="Save workflow").click()
        expect(page.get_by_text("Saved, version 1")).to_be_visible()
        saved = t.api("/v1/workflows")["workflows"]
        assert len(saved) == 1 and all(s.get("agent") in (None, "echoer", "helper", "reader") for s in saved[0]["steps"]), saved
        assert not any(tr.get("enabled") for tr in saved[0]["triggers"]), saved
        if saved[0]["name"] in ("day-brief", "mail-brief", "research-digest"):
            assert saved[0]["triggers"][0].get("missed") == "skip", saved
        page.get_by_role("button", name="Delete", exact=True).click()
        expect(page).to_have_url(base + "#workflows")

@section("the builder keeps a workflow as it was, but for what you change")
def builder_keeps(t):
    t.agents("echoer", "assistant")
    page, base = t.page, t.base
    uses = "{{ steps.first.output }}"
    steps = [
        {"id": "first", "type": "agent", "agent": "echoer", "input": "[\"a\", \"b\"]"},
        # Written as JSON and with no most items, by leaving both out.
        {"id": "each1", "type": "for_each", "items": "{{input}}", "body": [
            {"id": "one", "type": "agent", "agent": "echoer", "input": "{{vars.item}}"},
            {"id": "two", "type": "agent", "agent": "echoer", "input": "again {{steps.one.output}}"}]},
        # Its kind is kept in no variable.
        {"id": "sort", "type": "classify", "agent": "echoer", "input": "{{input}}", "options": ["bug", "other"],
         "on_error": [{"id": "let", "type": "set_variable", "name": "kind", "value": "none"}]},
        {"id": "read", "type": "tool", "agent": "assistant", "tool": "read_file", "arguments": {"path": uses}},
        {"id": "file", "type": "wait_file", "path": "/tmp/" + uses},
        {"id": "both", "type": "parallel", "branches": [{"workflow": "other", "input": uses}, {"workflow": "other", "input": "x"}]},
    ]
    t.call("PUT", "/v1/workflows", {"name": "other", "steps": [{"id": "task1", "type": "agent", "agent": "echoer", "input": "x"}]})
    made = t.call("PUT", "/v1/workflows", {"name": "kept", "steps": steps})
    saved = lambda: next(w for w in t.api("/v1/workflows")["workflows"] if w["name"] == "kept")
    page.goto(base + "#workflows/" + made["id"] + "/edit")
    page.get_by_label("Minutes limit").fill("5")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 2")).to_be_visible()
    assert saved()["steps"] == made["steps"], saved()["steps"]
    # Undo still goes back to before the last change, and redo returns.
    page.get_by_role("button", name="Undo").click()
    expect(page.get_by_label("Minutes limit")).to_have_value("")
    page.get_by_role("button", name="Redo").click()
    expect(page.get_by_label("Minutes limit")).to_have_value("5")
    # A step's new name is used wherever its answer was, however it was written.
    page.locator(".node", has_text="first").first.click()
    page.get_by_label("Step name").fill("start")
    page.keyboard.press("Tab")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 3")).to_be_visible()
    now = {s["id"]: s for s in saved()["steps"]}
    assert "first" not in json.dumps(list(now.values())), now
    assert now["read"]["arguments"] == {"path": "{{steps.start.output}}"}, now["read"]
    assert now["both"]["branches"][0]["input"] == "{{steps.start.output}}", now["both"]
    # In a copy of a block, a step uses the copy's own steps.
    page.locator('.node.for_each').click()
    page.get_by_role("button", name="Duplicate step").click()
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 4")).to_be_visible()
    copy = next(s for s in saved()["steps"] if s["type"] == "for_each" and s["id"] != "each1")
    assert copy["body"][1]["input"] == "again {{steps." + copy["body"][0]["id"] + ".output}}", copy


@section("branch, loop, and approval built on the canvas and run")
def section_13(t):
    t.agents("echoer")
    page, base, work, api, add_step, run_it = t.page, t.base, t.work, t.api, t.add_step, t.run_it
    # A workflow with a branch, a loop, and an approval, built on the canvas.
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("tour")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("urgent red\ngreen\nblue")
    add_step("if_else")
    page.get_by_label("Value to test").fill("{{steps.task1.output}}")
    page.get_by_label("Compared with").fill("urgent")
    page.get_by_label("Comparison").select_option("contains")
    expect(page.locator(".node.if_else .summary")).to_have_text("if {{steps.task1.output}} contains urgent")
    add_step("agent", "If yes, in if1")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("escalate")
    add_step("for_each")
    page.get_by_label("List", exact=True).fill("{{steps.task1.output}}")
    add_step("agent", "Repeat, in each1")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("paint {{vars.item}} number {{vars.item_index}}")
    add_step("approval")
    page.get_by_label("Question for you").fill("Painted. Last: {{steps.task3.output}}")
    # Undo and redo work on what was added.
    page.get_by_role("button", name="Undo").click()
    expect(page.locator(".node.approval .summary")).not_to_contain_text("Painted")
    page.get_by_role("button", name="Redo").click()
    expect(page.locator(".node.approval .summary")).to_contain_text("Painted")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    # What was saved holds the blocks inside the steps.
    saved = api("/v1/workflows")["workflows"][0]["steps"]
    assert [s["type"] for s in saved] == ["agent", "if_else", "for_each", "approval"], saved
    assert saved[1]["then"][0]["input"] == "escalate" and saved[1]["condition"]["all"][0]["op"] == "contains", saved
    assert saved[2]["body"][0]["agent"] == "echoer" and "else" not in saved[1], saved
    run_it("go")
    expect(page.locator(".step.approval pre")).to_contain_text("Painted. Last: echo: paint blue number 2")
    names = page.locator(".flow .stephead strong").all_inner_texts()
    assert names == ["task1", "task2", "task3", "task3", "task3", "approval1"], names
    expect(page.locator(".flow .stephead .muted").first).to_have_text("if1 then")
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="Approve").click()
    expect(page.locator(".pagehead .pill").first).to_have_text("Done")
    page.get_by_text("Variables").click()
    expect(page.locator("table.events")).to_contain_text("item_index")
    page.get_by_role("link", name="Open the workflow").click()
    page.get_by_role("link", name="Edit", exact=True).click()
    page.get_by_role("button", name="Delete", exact=True).click()



@section("a denied approval goes down its If denied steps")
def denied_branch(t):
    t.agents("echoer")
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("gatekeeper")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    add_step("approval")
    page.get_by_label("Question for you").fill("Send it?")
    page.get_by_label("Wait at most").fill("2h")
    expect(page.locator(".node.approval .summary")).to_have_text("Send it? · up to 2h")
    add_step("agent", "If denied, in approval1")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("keep it as a draft")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    gate = api("/v1/workflows")["workflows"][0]["steps"][1]
    assert gate["type"] == "approval" and gate["else"][0]["input"] == "keep it as a draft" and gate["duration"] == "2h", gate
    run_it("go")
    expect(page.locator(".step.approval pre")).to_have_text("Send it?")
    expect(page.locator(".step.approval")).to_contain_text("then it counts as denied")
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="Deny").click()
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    expect(page.locator(".flow .step").last).to_contain_text("echo: keep it as a draft")


@section("a failed run goes on from its failed step")
def run_again(t):
    t.agents("echoer", "assistant")
    t.call("PUT", "/v1/workflows", {"name": "loader", "steps": [
        {"id": "first", "type": "agent", "agent": "echoer", "input": "warm up"},
        {"id": "load", "type": "tool", "agent": "assistant", "tool": "read_file", "arguments": {"path": "work/later.txt"}},
        {"id": "after", "type": "agent", "agent": "echoer", "input": "it says {{steps.load.output}}"}]})
    page, base, api = t.page, t.base, t.api
    flow = api("/v1/workflows")["workflows"][0]
    run = t.call("POST", "/v1/workflows/" + flow["id"] + "/runs", {"input": "go"})
    page.goto(base + "#workflows/" + run["id"])
    expect(page.locator(".pagehead .pill").first).to_have_text("Failed", timeout=15000)
    # The cause is fixed; the run goes on from there.
    open(t.work + "/later.txt", "w").write("hello")
    page.get_by_role("button", name="Run again from the failed step").click()
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=15000)
    expect(page.locator(".flow .step").last).to_contain_text("echo: it says hello")
    steps = [s["id"] + ":" + s["state"] for s in t.api("/v1/workflow-runs/" + run["id"])["steps"]]
    assert steps == ["first:DONE", "load:FAILED", "load:DONE", "after:DONE"], steps


@section("one run at a time: a second run waits its turn")
def one_at_a_time(t):
    t.agents("echoer")
    page, base, api, run_it = t.page, t.base, t.api, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("serial")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    t.add_step("approval")
    page.get_by_label("Question for you").fill("Go on?")
    page.locator(".canvas").click(position={"x": 8, "y": 8})
    page.get_by_label("One run at a time").check()
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    flow = api("/v1/workflows")["workflows"][0]
    assert flow["limits"].get("one_at_a_time") is True, flow
    first = t.call("POST", "/v1/workflows/" + flow["id"] + "/runs", {"input": "one"})
    second = t.call("POST", "/v1/workflows/" + flow["id"] + "/runs", {"input": "two"})
    page.goto(base + "#workflows/" + first["id"])
    expect(page.locator(".step.approval pre")).to_have_text("Go on?", timeout=10000)
    page.goto(base + "#workflows/" + second["id"])
    expect(page.locator(".pagehead .pill").first).to_have_text("Queued")
    expect(page.get_by_text("Waits its turn")).to_be_visible()
    # The first finishes; the second begins.
    page.goto(base + "#workflows/" + first["id"])
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="Approve").click()
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    page.goto(base + "#workflows/" + second["id"])
    expect(page.locator(".step.approval pre")).to_have_text("Go on?", timeout=10000)


@section("leaving a loop early with a break step")
def break_step(t):
    t.agents("echoer")
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("first-only")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    add_step("for_each")
    page.get_by_label("List", exact=True).fill("{{input}}")
    add_step("agent", "Repeat, in each1")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("work on {{vars.item}}")
    add_step("break", "Repeat, in each1")
    expect(page.locator(".node.break .summary")).to_have_text("leaves the loop it is in")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    body = api("/v1/workflows")["workflows"][0]["steps"][1]["body"]
    assert [s["type"] for s in body] == ["agent", "break"], body
    run_it("red\ngreen\nblue")
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    names = page.locator(".flow .stephead strong").all_inner_texts()
    assert names == ["task1", "task2"], names
    expect(page.locator(".flow .step").last).to_contain_text("echo: work on red")
    # Each step says how long it took, and the timeline draws them.
    expect(page.locator(".flow .steptime")).to_have_count(2)
    page.get_by_text("Timeline").click()
    expect(page.locator(".timeline-bars .trow")).to_have_count(2)



@section("lanes run side by side inside one run")
def lanes(t):
    t.agents("echoer")
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("side-by-side")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("start {{input}}")
    add_step("together")
    expect(page.locator(".node.together .summary")).to_have_text("2 lanes at once")
    page.get_by_role("button", name="Add a lane").click()
    expect(page.locator(".node.together .summary")).to_have_text("3 lanes at once")
    page.get_by_role("button", name="Remove lane lane3").click()
    expect(page.locator(".node.together .summary")).to_have_text("2 lanes at once")
    for name, words in (("lane1", "left"), ("lane2", "right")):
        add_step("agent", "Lane " + name + ", in together1")
        page.get_by_label("Agent", exact=True).select_option("echoer")
        page.get_by_label("Instruction").fill(words + " {{steps.task1.output}}")
    add_step("agent")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("{{steps.task2.output}} + {{steps.task3.output}}")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    together = api("/v1/workflows")["workflows"][0]["steps"][1]
    assert together["type"] == "together" and [l["id"] for l in together["body"]] == ["lane1", "lane2"], together
    assert [l["body"][0]["id"] for l in together["body"]] == ["task2", "task3"], together
    run_it("now")
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=15000)
    expect(page.locator(".flow .step").last).to_contain_text(
        "echo: echo: left echo: start now + echo: right echo: start now")
    # The lanes reopen as they were saved.
    page.reload()
    page.goto(base + "#workflows")
    page.get_by_role("link", name="side-by-side").first.click()
    page.get_by_role("link", name="Edit").click()
    expect(page.get_by_role("group", name="Lane lane2, in together1", exact=True).locator(".node.agent")).to_have_count(1)

@section("undo steps run when the run fails later")
def undo_steps(t):
    t.agents("echoer", "assistant")
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("careful")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("make a draft")
    page.get_by_label("Undo if the run fails later").check()
    add_step("agent", "Undo task1")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("delete the draft")
    add_step("tool")
    tool = page.locator(".inspector")
    tool.get_by_label("Agent", exact=True).select_option("assistant")
    tool.get_by_label("Tool", exact=True).select_option("read_file")
    tool.locator("textarea").fill('{"path": "work/missing.txt"}')
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    first = api("/v1/workflows")["workflows"][0]["steps"][0]
    assert first["undo"][0]["input"] == "delete the draft", first
    run_it("go")
    expect(page.locator(".pagehead .pill").first).to_have_text("Failed", timeout=15000)
    expect(page.locator(".flow .step").last).to_contain_text("echo: delete the draft")
    names = page.locator(".flow .stephead strong").all_inner_texts()
    assert names == ["task1", "tool1", "task2"], names


@section("a web page watch is approved once, then looks by itself")
def watch_page(t):
    t.agents("echoer")
    t.call("PUT", "/v1/agents", {"name": "browser", "model": "fake:echo", "instructions": "x",
                                 "tools": ["web_fetch"], "allowed_hosts": ["shop.example"]})
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("price-watch")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    add_step("wait_url")
    inspector = page.locator(".inspector")
    inspector.get_by_label("Agent", exact=True).select_option("browser")
    inspector.get_by_label("Page to watch, an https address (may use values)").fill("https://shop.example/kettle")
    inspector.get_by_label("Look every").fill("10m")
    inspector.get_by_label("Wait for this text").fill("would read")
    expect(page.locator(".node.wait_url .summary")).to_have_text("shop.example/kettle every 10m, until would read")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    watch = api("/v1/workflows")["workflows"][0]["steps"][1]
    assert watch == {"id": "watch1", "type": "wait_url", "agent": "browser", "input": "https://shop.example/kettle",
                     "every": "10m", "duration": "24h", "value": "would read"}, watch
    run_it("go")
    # It asks once, saying exactly what it will do.
    expect(page.locator(".step.wait_url pre")).to_have_text(
        'Watch https://shop.example/kettle every 10m, until it shows "would read", for at most 24h?', timeout=10000)
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="Approve").click()
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=15000)
    expect(page.locator(".step.wait_url pre")).to_contain_text("test: would read https://shop.example/kettle")

@section("a switch sends the run down the matching case")
def section_14(t):
    t.agents("echoer")
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    # A switch: one lane on the canvas for each case, and one for Otherwise.
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("router")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    add_step("switch")
    page.get_by_label("Value to compare, such as an answer").fill("{{steps.task1.output}}")
    page.get_by_label("Case 1 matches").fill("echo: bug")
    page.get_by_label("Case 2 matches").fill("echo: question")
    page.get_by_label("Ignore capitals").check()
    add_step("agent", "Case 1, in switch1")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("fix it")
    expect(page.get_by_role("group", name="Otherwise, in switch1", exact=True)).to_be_visible()
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    router = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "router")
    assert router["steps"][1] == {"id": "switch1", "type": "switch", "value": "{{steps.task1.output}}", "ignore_case": True,
                                  "cases": [{"match": "echo: bug", "steps": [{"id": "task2", "type": "agent", "agent": "echoer", "input": "fix it"}]},
                                            {"match": "echo: question"}]}, router
    run_it("BUG")
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    expect(page.locator(".flow .stephead .muted").first).to_have_text('switch1 = "echo: bug"')
    page.get_by_role("link", name="Open the workflow").click()
    page.get_by_role("link", name="Edit", exact=True).click()
    page.get_by_role("button", name="Delete", exact=True).click()



@section("AI steps: classify and extract, built on the canvas and run")
def ai_steps(t):
    t.call("PUT", "/v1/agents", {"name": "reader", "model": "fake:fenced", "instructions": "x", "tools": []})
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("sorter")
    # The first step becomes a classify step: delete it after adding one.
    add_step("classify")
    inspector = page.locator(".inspector")
    inspector.get_by_label("Agent", exact=True).select_option("reader")
    inspector.get_by_label("Text to classify").fill("{{input}}")
    expect(page.locator(".node.classify .summary")).to_have_text("reader sorts into bug / question / other")
    add_step("extract")
    inspector.get_by_label("Agent", exact=True).select_option("reader")
    inspector.get_by_label("Text to read").fill('{"name": "Ana", "email": "{{vars.kind}}@example.com"}')
    inspector.get_by_label("Fields to take out").fill("name, email")
    page.locator(".node.agent").click()
    page.get_by_role("button", name="Delete step").click()
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    saved = api("/v1/workflows")["workflows"][0]["steps"]
    assert [s["type"] for s in saved] == ["classify", "extract"], saved
    assert saved[0]["options"] == ["bug", "question", "other"] and saved[0]["name"] == "kind", saved
    assert saved[1]["fields"] == ["name", "email"], saved
    run_it("Question")
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    expect(page.locator(".flow .step").nth(0)).to_contain_text("Kind: question")
    expect(page.locator(".flow .step").nth(1)).to_contain_text('"email":"question@example.com"')



@section("a parallel step runs two workflows at once")
def parallel_step(t):
    t.agents("echoer")
    for name in ("left", "right"):
        t.call("PUT", "/v1/workflows", {"name": name, "steps": [{"id": "s", "type": "agent", "agent": "echoer", "input": name + " {{input}}"}]})
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("fan")
    add_step("parallel")
    page.get_by_label("Workflow for branch 1").select_option("left")
    page.get_by_label("Workflow for branch 2").select_option("right")
    page.get_by_label("Input for branch 2").fill("{{input}}!")
    expect(page.locator(".node.parallel .summary")).to_have_text("runs left + right at once")
    page.locator(".node.agent").click()
    page.get_by_role("button", name="Delete step").click()
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    fan = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "fan")
    assert fan["steps"][0]["branches"] == [{"workflow": "left", "input": "{{input}}"}, {"workflow": "right", "input": "{{input}}!"}], fan
    run_it("go")
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=15000)
    first = page.locator(".flow .step").first
    expect(first.locator("ol.branches li")).to_have_count(2)
    expect(first).to_contain_text("echo: right go!")
    first.get_by_role("link", name="Branch 1").click()
    expect(page.locator(".pagehead h1")).to_have_text("left")


@section("Mac steps: a reminder asks first, the calendar is read without asking")
def mac_steps(t):
    t.agents("helper")
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("errands")
    page.get_by_role("group", name="Steps", exact=True).locator(":scope > .slot .plus").last.click()
    expect(page.locator(".picker-pop .group", has_text="Your Mac")).to_be_visible()
    # Reading mail is offered beside drafting it.
    for key, name in (("calendar_free", "Find free time"), ("calendar_update", "Change a calendar event"), ("mail_send", "Send an email"), ("mail_list", "Get my mail"), ("mail_read", "Read an email")):
        expect(page.locator(f'.picker-pop .option[data-key="{key}"]')).to_contain_text(name)
    page.locator('.picker-pop .option[data-key="calendar_list"]').click()
    add_step("reminders_add")
    inspector = page.locator(".inspector")
    # The agent that has the tool is chosen, and the arguments are plain fields.
    expect(inspector.get_by_label("Agent", exact=True)).to_have_value("helper")
    inspector.get_by_label("Title").fill("buy {{input}}")
    inspector.get_by_label("Due, such as tomorrow 9:00 (empty: none)").fill("tomorrow 18:00")
    page.locator(".node.agent").click()
    page.get_by_role("button", name="Delete step").click()
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    steps = api("/v1/workflows")["workflows"][0]["steps"]
    assert [s["tool"] for s in steps] == ["calendar_list", "reminders_add"], steps
    assert steps[1]["arguments"] == {"title": "buy {{input}}", "due": "tomorrow 18:00", "list": ""}, steps
    run_it("milk")
    expect(page.get_by_text("Allow this? Add a reminder", exact=False)).to_be_visible(timeout=10000)
    expect(page.locator(".card.attention pre")).to_contain_text(re.compile(r"Add a reminder: buy milk, due \w+ \d+ \w+ \d+ 18:00"))
    # The calendar was read without asking; under test nothing really ran.
    expect(page.locator(".flow .step").first).to_contain_text("test: would run osascript")
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="Approve").click()
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    expect(page.locator(".flow .step").nth(1)).to_contain_text('Added the reminder "buy milk".')


@section("data steps, a file wait, and a workflow that starts after another")
def data_and_after(t):
    t.agents("echoer")
    t.call("PUT", "/v1/workflows", {"name": "first", "steps": [{"id": "s", "type": "agent", "agent": "echoer", "input": "{{input}}"}]})
    page, base, api, add_step, run_it, work = t.page, t.base, t.api, t.add_step, t.run_it, t.work
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("second")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    add_step("split")
    page.get_by_label("Text to split").fill("{{input}}")
    page.get_by_label("Separator").fill(",")
    add_step("join")
    page.get_by_label("List to join, such as {{vars.results}}").fill("{{vars.list}}")
    page.get_by_label("Separator").fill(" + ")
    expect(page.locator(".node.join .summary")).to_have_text("text = {{vars.list}} joined")
    add_step("wait_file")
    page.get_by_label("File to wait for").fill(work + "/ready.txt")
    page.get_by_label("Wait at most").fill("10m")
    page.get_by_role("button", name="Trigger: when it starts").click()
    page.get_by_role("button", name="+ After another workflow").click()
    after = page.locator(".triggers .after")
    after.get_by_label("Workflow it follows").select_option("first")
    after.get_by_label("Switched on").check()
    expect(page.locator(".node.trigger .summary")).to_contain_text("After first is done")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    second = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "second")
    assert second["triggers"] == [{"id": "after1", "type": "after", "workflow": "first", "enabled": True}], second
    assert [s["type"] for s in second["steps"]] == ["agent", "split", "join", "wait_file"], second
    # The agent step went first on the canvas; move the work after the steps that shape it.
    steps = second["steps"]
    steps[0]["input"] = "{{vars.text}}"
    t.call("PUT", "/v1/workflows", {"name": "second", "triggers": second["triggers"], "steps": steps[1:] + steps[:1]})

    first = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "first")
    t.call("POST", "/v1/workflows/" + first["id"] + "/runs", {"input": "a,b"})
    # The first run has to finish before the second starts: on a slow machine
    # that takes a while, so ask the daemon rather than watch a page.
    follower = None
    for _ in range(60):
        follower = next((r for r in api("/v1/workflow-runs")["runs"] if r["name"] == "second"), None)
        if follower:
            break
        time.sleep(0.5)
    assert follower, "no run of second started after first"
    page.goto(base + "#runs/workflows")
    expect(page.locator(".timeline a.hrow", has_text="second")).to_have_count(1, timeout=10000)
    page.goto(base + "#workflows/" + follower["id"])
    # It waits for the file, then goes on.
    expect(page.locator(".flow .step.wait_file")).to_be_visible(timeout=10000)
    expect(page.locator(".pagehead .pill").first).not_to_have_text("Done")
    open(work + "/ready.txt", "w").write("x")
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=30000)
    expect(page.locator(".flow .step").last).to_contain_text("echo: echo: a + b")
    expect(page.locator(".runmeta")).to_contain_text("After another workflow")

@section("a code step runs Python in a sandbox")
def code_step(t):
    t.call("PUT", "/v1/agents", {"name": "coder", "model": "fake:echo", "instructions": "x", "tools": ["run_python"]})
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("counter")
    add_step("run_python")
    inspector = page.locator(".inspector")
    inspector.get_by_label("Agent", exact=True).select_option("coder")
    inspector.get_by_label("Python code").fill("import sys\nwords = sys.stdin.read().split()\nprint(len(words), 'words, last', words[-1])")
    page.locator(".node.agent").click()
    page.get_by_role("button", name="Delete step").click()
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    step = api("/v1/workflows")["workflows"][0]["steps"][0]
    assert step["tool"] == "run_python" and step["arguments"]["input"] == "{{input}}", step
    run_it("one two three")
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=15000)
    expect(page.locator(".flow .step").first).to_contain_text("3 words, last three")

@section("an ask step waits for an answer that later steps use")
def section_15(t):
    t.agents("echoer")
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    # Asking a person: the run waits, the answer becomes a variable.
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("asker")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    add_step("ask")
    page.get_by_label("Question", exact=True).fill("Ship {{steps.task1.output}}?")
    page.get_by_label("Answers to choose from").fill("yes\nno")
    add_step("agent")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("they said {{vars.answer}}")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    asker = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "asker")
    assert asker["steps"][1] == {"id": "ask1", "type": "ask", "message": "Ship {{steps.task1.output}}?",
                                 "options": ["yes", "no"], "name": "answer"}, asker
    run_it("v2")
    expect(page.locator(".pagehead .pill").first).to_have_text("Needs your answer")
    expect(page.locator(".step.ask pre")).to_have_text("Ship echo: v2?")
    page.wait_for_timeout(1000)
    page.get_by_role("button", name="yes", exact=True).click()
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=10000)
    expect(page.locator(".flow .step").nth(2)).to_contain_text("echo: they said yes")
    page.get_by_role("link", name="Open the workflow").click()
    page.get_by_role("link", name="Edit", exact=True).click()
    page.get_by_role("button", name="Delete", exact=True).click()


@section("a webhook call and a new file in a folder start runs")
def section_16(t):
    t.agents("echoer")
    page, base, url, api = t.page, t.base, t.url, t.api
    # A webhook and a folder watch: a program on this Mac, and a new file, start runs.
    inbox = pathlib.Path(tempfile.mkdtemp(prefix="aether-inbox-"))
    (inbox / "already-there.txt").write_text("x")
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("hooked")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_role("button", name="Trigger: when it starts").click()
    page.get_by_role("button", name="+ Add a webhook").click()
    page.locator(".triggers .webhook").get_by_label("Switched on").check()
    page.get_by_role("button", name="+ Add a folder watch").click()
    folder = page.locator(".triggers .folder")
    folder.get_by_label("Folder to watch").fill(str(inbox))
    folder.get_by_label("Only names like").fill("*.txt")
    folder.get_by_label("Switched on").check()
    expect(page.locator(".node.trigger .summary")).to_have_text(f"By hand · A webhook call · New files in {inbox.name} (*.txt)")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    hooked = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "hooked")
    assert hooked["triggers"] == [{"id": "hook1", "type": "webhook", "enabled": True},
                                  {"id": "folder1", "type": "folder", "folder": str(inbox), "pattern": "*.txt", "enabled": True}], hooked
    page.get_by_role("button", name="Trigger: when it starts").click()
    expect(page.locator(".hookbox")).to_contain_text("It has no secret yet.")
    page.get_by_role("button", name="Make a secret").click()
    shown = page.locator(".hookbox .secret pre")
    expect(shown).to_contain_text("X-Aether-Secret: whs_")
    secret = re.search(r"whs_[\w-]+", shown.inner_text()).group()
    hook_url = re.search(r"http://\S+/v1/hooks/hooked/hook1", shown.inner_text()).group()
    # The secret stays shown through the page's refreshes, until hidden.
    page.wait_for_timeout(2000)
    expect(shown).to_be_visible()
    call = urllib.request.Request(hook_url, data=b"from a script", method="POST", headers={"X-Aether-Secret": secret})
    with urllib.request.urlopen(call, timeout=10) as answer:
        assert answer.status == 202, answer.status
        hook_run = json.loads(answer.read())["run_id"]
    try:
        urllib.request.urlopen(urllib.request.Request(hook_url, data=b"x", method="POST", headers={"X-Aether-Secret": "whs_wrong"}), timeout=10)
        raise AssertionError("a wrong secret was taken")
    except urllib.error.HTTPError as refused:
        assert refused.code == 401, refused.code
    # A folder trigger looks every 5 s; files there at its first look are left alone.
    activity = page.locator(".timeractivity")
    expect(activity).to_contain_text("folder1: watching " + str(inbox))
    expect(activity).to_contain_text("began watching, leaving alone the 1 matching file already there", timeout=10000)
    (inbox / "new.txt").write_text("hello")
    (inbox / "skip.pdf").write_text("x")
    old = time.time() - 60
    for name in ("new.txt", "skip.pdf"):
        os.utime(inbox / name, (old, old))
    expect(activity).to_contain_text("started a run: new.txt", timeout=15000)
    expect(activity).to_contain_text("turned a call away")
    page.get_by_role("button", name="Hide it").click()
    expect(shown).to_have_count(0)
    expect(page.locator(".hookbox")).to_contain_text("Its secret was made")
    page.goto(url.split("#")[0] + "#workflows/" + hook_run)
    expect(page.locator(".runmeta")).to_contain_text("Webhook")
    page.locator(".pagetabs").get_by_role("link", name="Trigger").click()
    expect(page.locator("dl.factlist")).to_contain_text("hook1")
    expect(page.locator("dl.factlist")).to_contain_text("A webhook call")
    expect(page.get_by_role("heading", name="What the call sent")).to_be_visible()
    page.locator(".pagetabs").get_by_role("link", name="Steps").click()
    expect(page.locator(".flow .step").first).to_contain_text("echo: from a script", timeout=10000)
    runs = [r for r in api("/v1/workflow-runs")["runs"] if r["name"] == "hooked"]
    assert sorted(r["input"] for r in runs) == sorted(["from a script", str(inbox / "new.txt")]), runs
    page.get_by_role("link", name="Open the workflow").click()
    page.get_by_role("link", name="Edit", exact=True).click()
    page.get_by_role("button", name="Delete", exact=True).click()
    shutil.rmtree(inbox)


@section("a mail watch is built, saved, and opens again")
def mail_watch(t):
    t.agents("echoer")
    page, base, api = t.page, t.base, t.api
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("mailed")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_role("button", name="Trigger: when it starts").click()
    page.get_by_role("button", name="+ Add a mail watch").click()
    mail = page.locator(".triggers .mail")
    expect(mail).to_contain_text("asks you first")
    mail.get_by_label("From").fill("ana@example.com")
    mail.get_by_label("Subject has").fill("invoice")
    mail.get_by_label("Look every").fill("10m")
    mail.get_by_label("Switched on").check()
    expect(page.locator(".node.trigger .summary")).to_have_text("By hand · New mail from ana@example.com about invoice")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    mailed = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "mailed")
    assert mailed["triggers"] == [{"id": "mail1", "type": "mail", "from": "ana@example.com", "subject": "invoice",
                                   "every": "10m", "enabled": True}], mailed
    # Under test Mail is a stand-in with no mail, so no run starts by itself,
    # but the owner's daemon does look: it began watching.
    for _ in range(40):
        timers = api("/v1/workflows/" + mailed["id"] + "/timers")["timers"]
        details = [e.get("detail", "") for e in timers[0]["events"]]
        if any("began watching the inbox" in d for d in details):
            break
        page.wait_for_timeout(500)
    else:
        raise AssertionError(f"the mail watch did not begin: {timers}")
    assert timers[0]["from"] == "ana@example.com", timers
    page.reload()
    page.get_by_role("button", name="Trigger: when it starts").click()
    expect(page.locator(".triggers .mail").get_by_label("From")).to_have_value("ana@example.com")


@section("a notification goes to the phone only when its switch is on")
def notify_phone(t):
    t.agents("helper")
    page, base, api = t.page, t.base, t.api
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("told")
    t.add_step("notify")
    inspector = page.locator(".inspector")
    phone = inspector.get_by_label("Also send to my phone (Telegram): the message leaves the Mac")
    expect(phone).not_to_be_checked()
    phone.check()
    page.locator(".node.agent").click()
    page.get_by_role("button", name="Delete step").click()
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    told = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "told")
    assert told["steps"][0]["tool"] == "notify" and told["steps"][0]["arguments"]["phone"] is True, told


@section("a tool step reads a file with no model")
def section_17(t):
    t.agents("echoer", "assistant")
    t.note()
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    # A step that runs one tool of an agent, with no model.
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("tooled")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("warm up")
    add_step("tool")
    tool = page.locator(".inspector")
    tool.get_by_label("Agent", exact=True).select_option("assistant")
    tool.get_by_label("Tool", exact=True).select_option("read_file")
    tool.locator("textarea").fill('{"path": "work/note.txt"}')
    # Trying the step alone starts an ordinary run and saves nothing.
    tool.get_by_role("button", name="Try this step").click()
    tool.get_by_role("button", name="Run this step").click()
    expect(tool.get_by_text("Started. Open the run")).to_be_visible()
    tried = len([x for x in api("/v1/executions")["executions"] if x["input"] == "Run the tool read_file"])
    assert tried == 1, tried
    tool.get_by_role("button", name="Try this step").click()
    tool.get_by_label("Tries again", exact=True).fill("2")
    tool.get_by_label("Pause between tries", exact=True).fill("5s")
    add_step("agent")
    expect(page.locator(".node.agent")).to_have_count(2)
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("it says: {{steps.tool1.output}}")
    page.get_by_role("button", name="Trigger: when it starts").click()
    page.get_by_role("button", name="+ Add a timer").click()
    timer = page.locator(".triggers .timer")
    timer.locator("input[type=text]").first.fill("45m")
    timer.get_by_label("Switched on").check()
    timer.get_by_label("If a time is missed").select_option("skip")
    page.get_by_role("button", name="+ Add a timer").click()
    second = page.locator(".triggers .timer").nth(1)
    second.get_by_label("How often").select_option("cron")
    second.get_by_placeholder("0 9 * * MON-FRI").fill("0 9 * * MON-FRI")
    second.get_by_placeholder("this Mac's zone").fill("UTC")
    expect(page.locator(".node.trigger .summary")).to_have_text("By hand · Every 45m · At 0 9 * * MON-FRI (off)")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    triggers = api("/v1/workflows")["workflows"][0]["triggers"]
    assert triggers == [{"id": "timer1", "type": "timer", "every": "45m", "missed": "skip", "enabled": True},
                        {"id": "timer2", "type": "timer", "cron": "0 9 * * MON-FRI", "zone": "UTC"}], triggers
    retry = [s.get("retry") for s in api("/v1/workflows")["workflows"][0]["steps"]]
    assert retry == [None, {"max": 2, "wait": "5s"}, None], retry
    expect(page.get_by_role("button", name="Trigger: when it starts")).to_contain_text("Every 45m")
    page.get_by_role("button", name="Trigger: when it starts").click()
    # Timers are looked at every 5 s, and the page refreshes every 1.5 s.
    expect(page.locator(".timeractivity")).to_contain_text("timer1: next at", timeout=10000)
    expect(page.locator(".timeractivity")).to_contain_text("timer2: switched off")
    expect(page.locator(".timeractivity")).to_contain_text("No trigger has done anything yet.")
    run_it("go")
    expect(page.locator(".pagehead .pill").first).to_have_text("Done")
    expect(page.locator(".flow .step").nth(1)).to_contain_text("from the page")
    expect(page.locator(".flow .step").nth(2)).to_contain_text("echo: it says: from the page")


@section("a workflow step runs another workflow and shows its run")
def section_18(t):
    t.agents("echoer", "assistant")
    t.note()
    t.tooled()
    page, base, api, add_step, run_it = t.page, t.base, t.api, t.add_step, t.run_it
    # A step that runs that workflow as a run of its own, and takes its answer.
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("wrapper")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    # Clicking the empty canvas opens the workflow's own settings.
    page.locator(".canvas").click(position={"x": 8, "y": 8})
    page.get_by_placeholder("who, topic").fill("who, topic")
    page.get_by_label("Minutes limit").fill("90")
    page.get_by_label("Tokens limit").fill("50000")
    add_step("workflow")
    page.get_by_label("Workflow to run", exact=True).select_option("tooled")
    page.get_by_label("Input for it").fill("{{input}}")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    wrapper = next(w for w in api("/v1/workflows")["workflows"] if w["name"] == "wrapper")
    assert wrapper["params"] == ["who", "topic"], wrapper
    assert wrapper["limits"] == {"max_minutes": 90, "max_tokens": 50000}, wrapper
    run_it("wrapped")
    # It waits for a whole run of another workflow, so give it longer.
    expect(page.locator(".pagehead .pill").first).to_have_text("Done", timeout=20000)
    expect(page.locator(".flow .step").nth(1)).to_contain_text("echo: it says: from the page")
    page.get_by_role("link", name="Open its run").click()
    expect(page.locator(".pagehead h1")).to_have_text("tooled")
    expect(page.locator(".runmeta")).to_contain_text("A step of another run")
    page.go_back()
    page.get_by_role("link", name="Open the workflow").click()
    page.get_by_role("link", name="Edit", exact=True).click()

    # An earlier version can be read about and loaded back into the editor.
    page.get_by_role("button", name="Run a workflow subflow1").click()
    page.get_by_label("Input for it").fill("{{input}} again")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 2")).to_be_visible()
    page.get_by_text("Versions (2)").click()
    expect(page.locator(".versions")).to_contain_text("Changed subflow1 (input)")
    expect(page.locator(".versions")).to_contain_text("The first version.")
    page.get_by_role("button", name="Load into the editor").click()
    expect(page.get_by_text("Loaded version 1")).to_be_visible()
    page.get_by_role("button", name="Run a workflow subflow1").click()
    expect(page.get_by_label("Input for it")).to_have_value("{{input}}")

    # A workflow can be exported, duplicated, and imported. Timers come in off.
    with page.expect_download() as download:
        page.get_by_role("button", name="Export").click()
    exported = pathlib.Path(tempfile.mkdtemp()) / download.value.suggested_filename
    download.value.save_as(exported)
    data = json.loads(exported.read_text())
    assert download.value.suggested_filename == "wrapper.json" and data["name"] == "wrapper", data
    assert data["params"] == ["who", "topic"] and data["steps"][1]["workflow"] == "tooled", data
    assert all("enabled" not in t for t in data["triggers"]), data
    page.get_by_role("button", name="Duplicate", exact=True).click()
    expect(page.get_by_text("A copy of wrapper")).to_be_visible()
    expect(page.get_by_placeholder("my-workflow")).to_have_value("wrapper-copy")
    page.set_input_files("input[type=file]", str(exported))
    expect(page.get_by_text("Imported wrapper.json")).to_be_visible()
    expect(page.get_by_placeholder("my-workflow")).to_have_value("wrapper")
    bad = exported.with_name("bad.json")
    bad.write_text('{"name": "x"}')
    page.set_input_files("input[type=file]", str(bad))
    expect(page.get_by_text("That file is not a workflow Aether can read")).to_be_visible()
    for name in ("wrapper", "tooled"):
        page.goto(base + "#workflows")
        page.locator(".wflist").get_by_role("link", name=name, exact=True).click()
        page.get_by_role("link", name="Edit", exact=True).click()
        page.get_by_role("button", name="Delete", exact=True).click()
        expect(page).to_have_url(base + "#workflows")


@section("runs can be searched, filtered, and cleaned up")
def section_19(t):
    page, base = t.page, t.base
    # Finding runs in the list, and cleaning up old ones.
    # Runs on their own, so that this section has some whatever ran before.
    page.evaluate("""async () => {
        const headers = { "Content-Type": "application/json", Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") };
        const put = async (body) => (await fetch("/v1/agents", { method: "PUT", headers, body: JSON.stringify(body) })).json();
        for (const [name, model] of [["solo", "fake:echo"], ["flaky", "fake:fail"]]) {
            const a = await put({ name, model, instructions: "x", tools: [] });
            await fetch("/v1/agents/" + a.id + "/executions", { method: "POST", headers, body: JSON.stringify({ input: "on its own " + name }) });
        }
        const a = (await (await fetch("/v1/agents", { headers })).json()).agents.find((x) => x.name === "solo");
        await fetch("/v1/agents/" + a.id + "/executions", { method: "POST", headers, body: JSON.stringify({ input: "on its own again" }) });
    }""")
    page.goto(base + "#runs/direct")
    expect(page.get_by_role("heading", name="History")).to_be_visible()
    expect(page.locator(".timeline a.hrow[data-state]").first).to_be_visible()
    expect(page.locator(".timeline a.hrow", has_text="on its own flaky")).to_contain_text("Failed")
    total = page.locator(".timeline a.hrow[data-state]").count()
    assert total >= 3, total
    # The daemon searches answers too: only the echo answers say "echo:".
    page.get_by_label("Search history").fill("echo: on its own")
    expect(page.locator(".timeline a.hrow[data-state]")).not_to_have_count(total)
    expect(page.locator(".timeline a.hrow", has_text="on its own flaky")).to_have_count(0)
    expect(page.locator(".timeline a.hrow", has_text="on its own solo")).to_have_count(1)
    page.get_by_label("Search history").fill("zzz-nothing-has-this-text")
    expect(page.get_by_text("Nothing in your history has that.")).to_be_visible()
    page.get_by_label("Search history").fill("")
    expect(page.locator(".timeline a.hrow[data-state]:visible")).to_have_count(total)
    expect(page.locator(".filtertabs .tab", has_text="All").locator(".n")).to_have_text(str(total))
    page.locator(".filtertabs .tab", has_text="Failed").click()
    shown = page.locator(".timeline a.hrow[data-state]:visible").count()
    assert shown < total, (shown, total)
    page.locator(".filtertabs .tab", has_text="All").click()
    expect(page.locator(".timeline a.hrow[data-state]:visible")).to_have_count(total)
    # More than a page: the oldest come with "Show older".
    page.evaluate("""async () => {
        const headers = { "Content-Type": "application/json", Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") };
        const a = (await (await fetch("/v1/agents", { headers })).json()).agents.find((x) => x.name === "solo");
        for (let i = 0; i < 200; i++) {
            // The queue has a limit; wait for room when it is full.
            while ((await fetch("/v1/agents/" + a.id + "/executions", { method: "POST", headers, body: JSON.stringify({ input: "many " + i }) })).status === 429)
                await new Promise((r) => setTimeout(r, 100));
        }
    }""")
    page.goto(base + "#runs/direct")
    expect(page.locator(".timeline a.hrow")).to_have_count(200)
    expect(page.locator(".kchip.on .n")).to_have_text("200+")
    page.get_by_role("button", name="Show older").click()
    expect(page.locator(".timeline a.hrow")).to_have_count(total + 200)
    expect(page.get_by_role("button", name="Show older")).to_have_count(0)
    page.get_by_label("Days").fill("3650")
    page.get_by_role("button", name="Delete them…").click()
    expect(page.get_by_text("Nothing finished more than 3650 days ago.")).to_be_visible()


@section("Home: ask an agent at once, counts, and what happened lately")
def section_20(t):
    t.agents("echoer", "rememberer")
    t.run("echoer", "hi")
    expect(t.page.locator(".pagehead .pill")).to_have_text("Done")
    page, api = t.page, t.api
    # Home sums up what has happened: counts, a chart by day, recent runs.
    page.get_by_role("link", name="Home").click()
    expect(page.locator(".homehello h1")).to_contain_text("Good")
    expect(page.locator(".stat", has_text="Runs today").locator(".value")).not_to_have_text("0")
    expect(page.locator(".card", has_text="Recent").locator(".row").first).to_be_visible()
    stats = api("/v1/stats")
    assert len(stats["days"]) == 14 and stats["days"][-1]["runs"]["done"] > 0, stats["days"][-1]
    # The box on Home starts a chat with the agent chosen there.
    pick = page.get_by_label("Agent to ask")
    pick.select_option(pick.locator("option", has_text="rememberer").get_attribute("value"))
    page.get_by_label("Ask an agent").fill("hello from Home")
    page.keyboard.press("Enter")
    expect(page).to_have_url(re.compile(r"#chat/"))
    expect(page.locator(".msg.theirs .bubble").last).to_have_text("heard: hello from Home")
    expect(page.locator("#list .item.on")).to_contain_text("hello from Home")


@section("Connections keeps typed text across refreshes")
def section_21(t):
    page, base = t.page, t.base
    # Opening a screen while another is still loading must not leave the wrong
    # one: hold the Workflows data until Connections has been chosen.
    page.goto(base + "#runs")
    held = []
    page.route("**/v1/workflow-runs", lambda route: held.append(route))
    page.get_by_role("link", name="Workflows").click()
    page.wait_for_timeout(500)
    page.get_by_role("link", name="Connections").click()
    page.wait_for_timeout(300)
    for route in held:
        route.continue_()
    page.unroute("**/v1/workflow-runs")
    expect(page.get_by_role("heading", name="Add an MCP server")).to_be_visible()
    page.get_by_placeholder("files", exact=True).fill("kept")
    page.wait_for_timeout(2000)
    expect(page.get_by_placeholder("files", exact=True)).to_have_value("kept")


@section("removed an agent")
def section_22(t):
    t.agents("echoer", "rememberer")
    page, base = t.page, t.base
    page.goto(base + "#agents")
    page.locator(".card", has_text="echoer").get_by_role("link", name="Details").click()
    page.get_by_role("button", name="Remove").click()
    expect(page.get_by_role("heading", name="Agents")).to_be_visible()
    expect(page.locator(".card h2", has_text="echoer")).to_have_count(0)


@section("accounts: add one, sign out, sign in with a password")
def section_23(t):
    page, base = t.page, t.base
    # Accounts: an admin adds one; signing out shows the sign-in page, which
    # refuses a wrong password and takes the right one.
    page.goto(base + "#users")
    expect(page.get_by_role("heading", name="Accounts")).to_be_visible()
    page.get_by_label("New account's name").fill("ana")
    page.get_by_label("New account's password").fill("ana has a long password")
    page.get_by_label("Role").select_option("admin")
    page.get_by_role("button", name="Add account").click()
    expect(page.locator(".userrow", has_text="ana")).to_be_visible()
    # A first password needs no current one; the next change asks for it.
    page.goto(base + "#account")
    first, second = "the owner has a password", "the owner has another one"
    for label in ("New password", "New password again"):
        page.get_by_label(label, exact=True).fill(first)
    page.get_by_role("button", name="Change password").click()
    expect(page.get_by_text("Other browsers signed in as you are signed out.")).to_be_visible()
    page.get_by_label("Current password").fill(first)
    for label in ("New password", "New password again"):
        page.get_by_label(label, exact=True).fill(second)
    page.get_by_role("button", name="Change password").click()
    expect(page.get_by_label("Current password")).to_have_value("")

    def leave_work(name):
        page.goto(base + "#workflows/new")
        page.get_by_label("Workflow name").fill(name)

    def end_session():
        t.call("POST", "/v1/logout")
        page.goto(base + "#agents")
        expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()

    def sign_in_as(name, password):
        page.get_by_label("Name").fill(name)
        page.get_by_label("Password").fill(password)
        page.get_by_role("button", name="Sign in").click()
        expect(page.locator("#who")).to_have_text(name)
        expect(page.get_by_role("heading", name="Sign in to Aether")).to_have_count(0)

    def work_left():
        page.goto(base + "#workflows/new")
        return page.get_by_label("Workflow name").input_value()

    # What one person was doing is not shown to the next in the same tab, by
    # signing out or by a session that ended; the same person finds it again.
    leave_work("owners-secret")
    end_session()
    sign_in_as("ana", "ana has a long password")
    assert work_left() == ""
    leave_work("anas-draft")
    end_session()
    sign_in_as("ana", "ana has a long password")
    assert work_left() == "anas-draft"
    page.get_by_role("button", name="Sign out").click()
    expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()
    sign_in_as("owner", second)
    assert work_left() == ""
    page.get_by_role("button", name="Sign out").click()
    expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()
    page.get_by_label("Name").fill("ana")
    page.get_by_label("Password").fill("not the password")
    page.get_by_role("button", name="Sign in").click()
    expect(page.get_by_text("wrong name or password")).to_be_visible()
    page.get_by_label("Password").fill("ana has a long password")
    page.get_by_role("button", name="Sign in").click()
    expect(page.locator("#who")).to_have_text("ana")
    expect(page).to_have_url(re.compile(r"#home$"))



def totp(secret, at=None):
    """The six-digit code an authenticator app shows (RFC 6238)."""
    import base64, hashlib, hmac, struct
    key = base64.b32decode(secret + "=" * (-len(secret) % 8))
    mac = hmac.new(key, struct.pack(">Q", int((at or time.time()) // 30)), hashlib.sha1).digest()
    n = struct.unpack(">I", mac[mac[-1] & 15:][:4])[0] & 0x7FFFFFFF
    return "%06d" % (n % 1000000)


@section("two-step sign-in: set up with an app, then a code or a recovery code")
def two_step(t):
    t.accounts()
    page, base = t.page, t.base

    def sign_in(name, password, code=None):
        page.get_by_role("button", name="Sign out").click()
        expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()
        page.get_by_label("Name").fill(name)
        page.get_by_label("Password").fill(password)
        page.get_by_role("button", name="Sign in").click()

    sign_in("ana", "ana has a long password")
    expect(page).to_have_url(re.compile(r"#home$"))
    expect(page.locator("#who")).to_be_visible()
    page.goto(base + "#account")
    page.get_by_role("button", name="Set it up").click()
    key = page.get_by_label("Key for the app").inner_text().replace(" ", "")
    page.get_by_label("Code from the app").fill("000000")
    page.get_by_role("button", name="Turn on").click()
    expect(page.get_by_text("not the one the app shows now")).to_be_visible()
    page.get_by_label("Code from the app").fill(totp(key))
    page.get_by_role("button", name="Turn on").click()
    codes = page.locator("pre.recovery")
    expect(codes).to_be_visible()
    recovery = codes.inner_text().split()
    assert len(recovery) == 10, recovery
    page.get_by_role("button", name="I have kept them").click()
    expect(page.get_by_text("10 recovery codes left.")).to_be_visible()

    # The password alone now asks for a code; a recovery code signs in once.
    sign_in("ana", "ana has a long password")
    code = page.get_by_label("Code", exact=True)
    expect(code).to_be_visible()
    expect(page.locator("#who")).not_to_be_visible()
    code.fill("000000")
    page.get_by_role("button", name="Sign in").click()
    expect(page.get_by_text("wrong code, or one used already")).to_be_visible()
    code.fill(recovery[0])
    page.get_by_role("button", name="Sign in").click()
    # The sidebar keeps the last name while signed out: wait for Home itself.
    expect(page).to_have_url(re.compile(r"#home$"))
    expect(page.locator("#who")).to_be_visible()
    page.goto(base + "#account")
    expect(page.get_by_text("9 recovery codes left.")).to_be_visible()
    # Turning it off takes the password again.
    page.get_by_label("Password, to turn it off").fill("ana has a long password")
    page.get_by_role("button", name="Turn off two-step sign-in").click()
    expect(page.get_by_role("button", name="Set it up")).to_be_visible()

@section("a member has an Aether of their own")
def section_24(t):
    page, base = t.page, t.base
    # A member's Aether is their own, and starts empty; their agents reach
    # nothing outside it until an admin allows more.
    page.goto(base + "#users")
    page.get_by_label("New account's name").fill("bo")
    page.get_by_label("New account's password").fill("bo has a long password")
    page.get_by_label("Role").select_option("member")
    page.get_by_role("button", name="Add account").click()
    expect(page.locator(".userrow", has_text="bo")).to_be_visible()
    page.get_by_role("button", name="Sign out").click()
    expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()
    page.get_by_label("Name").fill("bo")
    page.get_by_label("Password").fill("bo has a long password")
    page.get_by_role("button", name="Sign in").click()
    expect(page.locator("#who")).to_have_text("bo")
    expect(page.get_by_role("heading", name="No agents yet")).to_be_visible()
    expect(page.locator("#users-link")).to_be_hidden()
    expect(page.locator("#connections-link")).to_be_hidden()
    page.get_by_role("link", name="Create an agent").click()
    expect(page.locator("label.ability")).to_have_count(2)
    expect(page.get_by_text("An admin can allow folders")).to_be_visible()


@section("an admin grants a member a folder")
def grants_a_folder(t):
    t.accounts()
    page, base, work = t.page, t.base, t.work
    # An admin grants a member a folder; the member's agents may then read it.
    page.get_by_role("button", name="Sign out").click()
    expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()
    page.get_by_label("Name").fill("ana")
    page.get_by_label("Password").fill("ana has a long password")
    page.get_by_role("button", name="Sign in").click()
    expect(page.locator("#who")).to_have_text("ana")
    page.goto(base + "#users")
    bo = page.locator(".userrow", has_text="bo")
    bo.locator("details.access summary").click()
    page.get_by_label("Folders they may read for bo").fill(work)
    bo.get_by_role("button", name="Save access").click()
    expect(bo.locator("details.access summary")).to_contain_text("reads 1 folder")
    page.get_by_role("button", name="Sign out").click()
    expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()
    page.get_by_label("Name").fill("bo")
    page.get_by_label("Password").fill("bo has a long password")
    page.get_by_role("button", name="Sign in").click()
    expect(page.locator("#who")).to_have_text("bo")
    page.goto(base + "#agents/new")
    expect(page.locator("label.ability", has_text="Read files")).to_be_visible()
    expect(page.locator(".field:has-text('Folder it works in') textarea")).to_have_value(work)



@section("a question goes to the person it names; admins answer the rest")
def asked_across(t):
    t.accounts()
    t.agents("echoer")
    page, base, api, add_step = t.page, t.base, t.api, t.add_step

    def sign_in(name):
        page.get_by_role("button", name="Sign out").click()
        expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()
        page.get_by_label("Name").fill(name)
        page.get_by_label("Password").fill(name + " has a long password")
        page.get_by_role("button", name="Sign in").click()
        expect(page.locator("#who")).to_have_text(name)

    # The owner builds a workflow whose approval asks bo.
    page.goto(base + "#workflows")
    page.get_by_role("link", name="New workflow").click()
    page.get_by_placeholder("my-workflow").fill("pay")
    page.get_by_label("Agent", exact=True).select_option("echoer")
    page.get_by_label("Instruction").fill("draft the payment")
    add_step("approval")
    inspector = page.locator(".inspector")
    inspector.get_by_label("Question for you").fill("Pay 12,000 to Acme?")
    inspector.get_by_label("Who answers").fill("bo")
    expect(page.locator(".node.approval .summary")).to_have_text("Pay 12,000 to Acme? · asks bo")
    page.get_by_role("button", name="Save workflow").click()
    expect(page.get_by_text("Saved, version 1")).to_be_visible()
    pay = api("/v1/workflows")["workflows"][0]
    assert pay["steps"][1]["approver"] == "bo", pay
    tidy = t.call("PUT", "/v1/workflows", {"name": "tidy", "steps": [{"id": "ok", "type": "approval", "message": "Tidy the folder?"}]})
    pay_run = t.call("POST", "/v1/workflows/" + pay["id"] + "/runs", {"input": "x"})
    tidy_run = t.call("POST", "/v1/workflows/" + tidy["id"] + "/runs", {"input": "x"})
    for run in (pay_run, tidy_run):
        for _ in range(100):
            if api("/v1/workflow-runs/" + run["id"])["state"] == "WAITING_FOR_APPROVAL":
                break
            page.wait_for_timeout(100)

    # Bo is asked only what names him, sees only the question, and answers it.
    sign_in("bo")
    page.goto(base + "#inbox")
    card = page.locator(".inboxitem", has_text="Workflow pay")
    expect(card).to_contain_text("The owner asks you")
    expect(card.locator("pre")).to_have_text("Pay 12,000 to Acme?")
    expect(card.locator("a.button")).to_have_count(0)
    expect(page.locator(".inboxitem", has_text="Workflow tidy")).to_have_count(0)
    page.wait_for_timeout(1000)
    card.get_by_role("button", name="Approve").click()
    expect(page.get_by_text("Nothing needs you")).to_be_visible(timeout=10000)

    # Ana, an admin, answers what names no one, and not what named bo.
    sign_in("ana")
    page.goto(base + "#inbox")
    card = page.locator(".inboxitem", has_text="Workflow tidy")
    expect(card).to_contain_text("The owner asks an admin")
    expect(page.locator(".inboxitem", has_text="Workflow pay")).to_have_count(0)
    page.wait_for_timeout(1000)
    card.get_by_role("button", name="Approve").click()
    expect(page.get_by_text("Nothing needs you")).to_be_visible(timeout=10000)
    for run in (pay_run, tidy_run):
        for _ in range(100):
            if api("/v1/accounts/owner/workflow-runs/" + run["id"])["state"] == "COMPLETED":
                break
            page.wait_for_timeout(100)
        assert api("/v1/accounts/owner/workflow-runs/" + run["id"])["state"] == "COMPLETED", run

    # She looks at the owner's workflows, and goes back to her own.
    page.goto(base + "#workflows")
    page.get_by_label("Whose workflows").select_option("owner")
    expect(page.get_by_role("heading", name="owner's workflows")).to_be_visible()
    expect(page.locator(".wfrow")).to_have_count(2)
    expect(page.locator("#viewing")).to_contain_text("You are looking at owner's workflows")
    page.locator(".wfrow", has_text="pay").locator("a.strong").click()
    expect(page.locator("#viewing")).to_be_visible()
    page.goto(base + "#agents")
    expect(page.locator("#viewing")).to_have_count(0)
    page.goto(base + "#workflows")
    expect(page.get_by_role("heading", name="Workflows", exact=True)).to_be_visible()
    expect(page.locator(".wfrow")).to_have_count(0)


@section("a finished run replays, saves as a test case, and tries another model")
def replay_a_run(t):
    t.agents("echoer")
    page = t.page
    t.run("echoer", "say hi")
    expect(page.locator(".pagehead .pill")).to_have_text("Done", timeout=10000)
    card = page.locator(".card.replay")
    card.get_by_role("button", name="Replay").click()
    expect(card.locator(".replayout")).to_contain_text("Replays the same")
    expect(card.locator(".replayout")).to_contain_text("1 answer, 0 tool calls")
    with page.expect_download() as download:
        card.get_by_role("button", name="Save as test case").click()
    saved = pathlib.Path(tempfile.mkdtemp()) / download.value.suggested_filename
    download.value.save_as(saved)
    case = json.loads(saved.read_text())
    assert case["input"] == "say hi" and case["result"]["output"] == "echo: say hi" and len(case["turns"]) == 1, case
    # Another model, with the recorded tool results.
    card.get_by_label("Try with model").select_option("test:instructions")
    card.get_by_role("button", name="Try").click()
    expect(card.locator(".replayout")).to_contain_text("With test:instructions: ended completed")
    expect(card.locator(".replayout pre")).to_have_text("x")


@section("a folder is indexed, searched by words and meaning, and an agent finds a passage in it")
def search_index(t):
    page, work = t.page, t.work
    pathlib.Path(work, "house.md").write_text("# House\n\n## Kitchen\n\nThe carpenter's quote for the kitchen is ready.\n")
    # A Word document, made by the Mac's own textutil, is read in the sandbox.
    pathlib.Path(work, "lease.txt").write_text("The rent of the flat in Kothrud is due on the fifth.\n")
    subprocess.run(["/usr/bin/textutil", "-convert", "docx", str(pathlib.Path(work, "lease.txt")),
                    "-output", str(pathlib.Path(work, "lease.docx"))], check=True)
    pathlib.Path(work, "lease.txt").unlink()
    src = t.call("POST", "/v1/search/sources", {"folder": work})
    # Adding a folder wakes the daemon's indexer.
    for _ in range(100):
        listed = next(s for s in t.api("/v1/search/sources")["sources"] if s["id"] == src["id"])
        if listed["files"] >= 2:
            break
        page.wait_for_timeout(100)
    assert listed["files"] >= 2 and listed["passages"] >= 2, listed
    hits = t.call("POST", "/v1/search", {"query": "rent Kothrud"})["hits"]
    assert hits and hits[0]["path"].endswith("lease.docx"), hits
    hits = t.call("POST", "/v1/search", {"query": "carpenters quote"})["hits"]
    assert hits and hits[0]["path"].endswith("house.md") and hits[0]["heading"] == "House > Kitchen", hits
    # An agent with the tool, and the folder, finds it too.
    t.call("PUT", "/v1/agents", {"name": "finder", "model": "fake:call-search_index", "instructions": "x",
                                 "tools": ["search_index"], "allowed_paths": [work]})
    t.run("finder", '{"query": "kitchen quote"}')
    expect(page.locator(".pagehead .pill")).to_have_text("Done", timeout=10000)
    expect(page.locator(".activity")).to_contain_text("Searched the index")
    expect(page.locator(".answer, .card").filter(has_text="House > Kitchen").first).to_be_visible()
    # Searched by meaning too: the test embedding model gives every passage a
    # vector, and a passage found both ways says so.
    t.call("PATCH", "/v1/search/sources/" + src["id"], {"embedder": "fake:embed"})
    t.call("POST", "/v1/search/scan")
    for _ in range(100):
        listed = next(s for s in t.api("/v1/search/sources")["sources"] if s["id"] == src["id"])
        if listed["embedded"] >= listed["passages"] > 0:
            break
        page.wait_for_timeout(100)
    assert listed["embedded"] == listed["passages"], listed
    found = t.call("POST", "/v1/search", {"query": "carpenter quote"})
    assert found["hits"][0]["found"] == "both" and "note" not in found, found


@section("the Search page: add a folder, search it, change its model, find it from ⌘K")
def search_page(t):
    page, base, work = t.page, t.base, t.work
    pathlib.Path(work, "garden.md").write_text("# Garden\n\nPlant tulsi in March, near the window.\n")
    page.goto(base + "#search")
    expect(page.get_by_text("None yet.")).to_be_visible()
    page.get_by_label("Folder to search").fill(work)
    page.get_by_label("Model that makes vectors").fill("fake:embed")
    page.get_by_role("button", name="Add folder").click()
    row = page.locator(".srcrow", has_text=work)
    expect(row).to_contain_text("Words and meaning · fake:embed")
    # The indexer runs on its own; the page shows it when it is done.
    for _ in range(100):
        if "1 of 1 passages ready" in row.inner_text():
            break
        page.wait_for_timeout(200)
        page.get_by_role("button", name="Scan now").click()
    expect(row).to_contain_text("1 file, 1 passages")
    expect(row).to_contain_text("1 of 1 passages ready")
    page.get_by_label("Search your files").fill("tulsi window")
    page.get_by_label("Search your files").press("Enter")
    hit = page.locator(".card.hit").first
    expect(hit).to_contain_text("garden.md:1")
    expect(hit).to_contain_text("Garden · by words and meaning")
    expect(hit.locator("pre")).to_contain_text("Plant tulsi in March")
    # Words only, then from ⌘K.
    row.get_by_label("Model for " + work).fill("")
    row.get_by_role("button", name="Set model").click()
    expect(row).to_contain_text("Words only")
    page.keyboard.press("Control+k")
    page.get_by_label("Search Aether").fill("march")
    page.locator(".pal-row", has_text="Search files for").click()
    expect(page.locator(".card.hit").first).to_contain_text("Garden · by words")
    page.once("dialog", lambda d: d.accept())
    row.get_by_role("button", name="Stop searching " + work).click()
    expect(page.get_by_text("None yet.")).to_be_visible()

@section("the audit log shows who did what")
def section_26(t):
    grants_a_folder(t)
    page, base = t.page, t.base
    # The audit log is for admins: a member has no link to it, and the
    # page tells them so. An admin sees every account's and checks the
    # chain of hashes.
    expect(page.locator("#audit-link")).to_be_hidden()
    page.goto(base + "#audit")
    expect(page.get_by_role("heading", name="For admins only")).to_be_visible()
    page.get_by_role("button", name="Sign out").click()
    expect(page.get_by_role("heading", name="Sign in to Aether")).to_be_visible()
    page.get_by_label("Name").fill("ana")
    page.get_by_label("Password").fill("ana has a long password")
    page.get_by_role("button", name="Sign in").click()
    expect(page.locator("#who")).to_have_text("ana")
    page.goto(base + "#audit")
    log = page.locator("table.audit")
    expect(log.locator("tr", has_text="Access changed").first).to_contain_text("ana")
    expect(log.locator("tr", has_text="Signed in").filter(has_text="bo").first).to_be_visible()
    page.get_by_label("Kind of entry").select_option("account_added")
    expect(page.locator("table.audit tbody tr")).to_have_count(2)
    page.get_by_role("button", name="Check the chain").click()
    expect(page.get_by_text("The chain is intact")).to_be_visible()


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def build(base):
    binaries = base / "bin"
    subprocess.run(["go", "build", "-o", str(binaries) + os.sep, "./cmd/..."], cwd=ROOT, check=True)
    return binaries


def start(binaries, base):
    """Starts a daemon in base, and returns it with a page address."""
    # Nothing of the user's is used: its own data folder, port, and no keys.
    env = {k: v for k, v in os.environ.items() if not k.endswith("_API_KEY")}
    env.update(AETHER_HOME=str(base / "home"), AETHER_ADDR=f"127.0.0.1:{free_port()}", AETHER_TEST_MODELS="1")
    daemon = subprocess.Popen([str(binaries / "aetherd")], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    cli = [str(binaries / "aether")]
    for _ in range(100):
        if subprocess.run(cli + ["agent", "list"], env=env, capture_output=True).returncode == 0:
            break
        if daemon.poll() is not None:
            sys.exit("the daemon stopped: " + daemon.stderr.read().decode())
        time.sleep(0.1)
    printed = subprocess.run(cli + ["ui", "-admin", "-print"], env=env, capture_output=True, text=True, check=True)
    return daemon, re.search(r"http://\S+", printed.stdout).group()


def show_test_models(route):
    # The page hides test models; rename them so that these runs can be
    # seen, and back again in what the page sends.
    try:
        sent = route.request.post_data
        if sent and '"test:' in sent:
            response = route.fetch(post_data=sent.replace('"test:', '"fake:'))
        else:
            response = route.fetch()
        route.fulfill(response=response, body=response.text().replace('"fake:', '"test:'))
    except Exception as error:
        # A reply that comes as the section's browser closes has no page to
        # go to; anything else is a real problem.
        if "disposed" not in str(error) and "closed" not in str(error):
            raise


def check(p, url, work, name, fn):
    """Runs one section in a Chrome of its own; returns what the page reported."""
    problems = []
    browser = p.chromium.launch(channel="chrome")
    try:
        page = browser.new_page(viewport={"width": 1280, "height": 800})
        # Which section, and where in the page's code, say what to fix.
        page.on("pageerror", lambda e: problems.append(f"page error in '{name}': {e}\n{e.stack}"))
        # A refused sign-in, two-step code, or chat model change is meant to
        # fail, and the browser logs it as an error.
        expected = lambda m: "Failed to load resource" in m.text and (m.location.get("url", "").endswith(("/v1/login", "/v1/me/two-step/enable"))
                                                                     or ("409" in m.text and "/v1/chats/" in m.location.get("url", "")))
        # The accounts section ends a session under the page.
        ended = lambda m: name.startswith("accounts:") and "401" in m.text
        page.on("console", lambda m: m.type == "error" and not expected(m) and not ended(m) and problems.append(f"console in '{name}': {m.text} {m.location.get('url')}"))
        page.on("dialog", lambda d: d.accept())
        page.route(re.compile(r".*/v1/(agents|executions|models|chats|replay).*"), show_test_models)
        page.goto(url)
        # The page opens on Home, then keeps its session when the sign-in code
        # has been exchanged: wait for the session, or a section's first call
        # can go out without one (it did, on a slow CI machine).
        expect(page).to_have_url(re.compile(r"#home$"))
        page.wait_for_function("() => !!sessionStorage.getItem('aether-session')")
        fn(Test(page, url, work))
    finally:
        # Hooks still at work when the browser closes would fail later, in
        # whatever runs next.
        try:
            page.unroute_all(behavior="ignoreErrors")
        except Exception:
            pass
        browser.close()
    return problems


def chosen(args):
    if not args:
        return list(enumerate(SECTIONS, 1))
    picked = []
    for arg in args:
        found = [(i, s) for i, s in enumerate(SECTIONS, 1)
                 if (arg.isdigit() and int(arg) == i) or (not arg.isdigit() and arg.lower() in s[0].lower())]
        if not found:
            sys.exit(f"no section matches {arg!r}; see --list")
        picked += [f for f in found if f not in picked]
    return picked


def main():
    args = sys.argv[1:]
    if args == ["--list"]:
        for i, (name, _) in enumerate(SECTIONS, 1):
            print(f"{i:3}  {name}")
        return
    picked = chosen(args)
    # A short path: the socket inside it has a length limit.
    top = pathlib.Path(tempfile.mkdtemp(prefix="ae.", dir="/tmp")).resolve()
    problems, failed = [], []
    try:
        binaries = build(top)
        with sync_playwright() as p:
            for i, (name, fn) in picked:
                base = top / str(i)
                for sub in ("home", "work"):
                    (base / sub).mkdir(mode=0o700, parents=True)
                began = time.time()
                daemon, url = start(binaries, base)
                try:
                    problems += check(p, url, str(base / "work"), name, fn)
                    print(f"ok {i}: {name} ({time.time() - began:.1f} s)", flush=True)
                except Exception:
                    failed.append(f"{i}: {name}")
                    print(f"FAILED {i}: {name} ({time.time() - began:.1f} s)\n{traceback.format_exc()}", flush=True)
                finally:
                    daemon.terminate()
                    daemon.wait(timeout=30)
    finally:
        shutil.rmtree(top, ignore_errors=True)
    if failed or problems:
        sys.exit("\n".join(["failed sections:"] + failed if failed else []) + ("\nthe page reported errors:\n" + "\n".join(problems) if problems else ""))
    print("every chosen section works" if args else "every screen works")


if __name__ == "__main__":
    main()
