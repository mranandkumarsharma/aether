"""Drives every screen of the web page in Chrome against a throwaway daemon.

It uses the test models, so it needs no API key and makes no model calls. Run:

    uv run --no-project --python 3.12 --with playwright==1.66.0 python tests/browser/page_test.py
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

from playwright.sync_api import expect, sync_playwright

ROOT = pathlib.Path(__file__).resolve().parents[2]


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def start(base):
    """Builds Aether, starts a daemon in base, and returns it with a page address."""
    binaries = base / "bin"
    subprocess.run(["go", "build", "-o", str(binaries) + os.sep, "./cmd/..."], cwd=ROOT, check=True)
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


def check(url, work):
    """Walks through the page; work is a folder the agents may change."""
    problems = []

    def show_test_models(route):
        # The page hides test models; rename them so that these runs can be seen.
        response = route.fetch()
        route.fulfill(response=response, body=response.text().replace('"fake:', '"test:'))

    def step(name):
        print("ok:", name)

    with sync_playwright() as p:
        browser = p.chromium.launch(channel="chrome")
        page = browser.new_page(viewport={"width": 1280, "height": 800})
        page.on("pageerror", lambda e: problems.append(f"page error: {e}"))
        page.on("console", lambda m: m.type == "error" and problems.append(f"console: {m.text} {m.location.get('url')}"))
        page.on("dialog", lambda d: d.accept())
        page.route(re.compile(r".*/v1/(agents|executions).*"), show_test_models)
        base = url.split("#")[0]
        page.goto(url)

        expect(page.get_by_role("heading", name="New run")).to_be_visible()
        expect(page.get_by_text("No agents yet")).to_be_visible()
        step("signed in; empty Runs screen")

        # Create an agent with the form, then edit it.
        page.get_by_role("link", name="Create an agent").click()
        page.locator(".field:has-text('Folder it works in') textarea").fill(work)
        page.get_by_text("Read web pages").click()
        expect(page.get_by_text("Web sites it may use")).to_be_visible()
        page.get_by_text("Read web pages").click()
        expect(page.get_by_text("Web sites it may use")).to_be_hidden()
        page.get_by_role("button", name="Create agent").click()
        expect(page.get_by_role("button", name="Start run")).to_be_visible()
        step("created an agent with the form; Runs preselects it")
        page.goto(base + "#agents")
        page.get_by_role("link", name="Details").first.click()
        expect(page.get_by_role("heading", name="May read")).to_be_visible()
        page.get_by_role("link", name="Edit", exact=True).click()
        page.get_by_text("More options").click()
        page.locator(".field:has-text('Instructions') textarea").fill("Be brief.")
        page.get_by_role("button", name="Save changes").click()
        expect(page.get_by_role("button", name="Start run")).to_be_visible()
        step("agent details and edit")

        # Agents with test models, so that runs need no network.
        page.evaluate("""async (work) => {
            const put = (body) => fetch("/v1/agents", { method: "PUT", body: JSON.stringify(body),
                headers: { "Content-Type": "application/json", Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } })
                .then(async (r) => { if (!r.ok) throw new Error(await r.text()); });
            await put({ name: "writer", model: "fake:call-write_file", instructions: "x", tools: ["write_file"], write_paths: [work] });
            await put({ name: "echoer", model: "fake:echo", instructions: "x", tools: [] });
            await put({ name: "typist", model: "fake:stream-4s", instructions: "x", tools: [] });
        }""", work)

        def run(agent, text):
            page.goto(base + "#runs")
            select = page.get_by_label("Agent")
            value = select.locator("option", has_text=agent).get_attribute("value")
            select.select_option(value)
            page.locator("textarea").fill(text)
            page.get_by_role("button", name="Start run").click()

        run("echoer", "hi\n\n## Title\n\n- **bold** and `code`\n\n| a | b |\n|---|---|\n| 1 | <img src=x> |")
        expect(page.locator(".md strong")).to_have_text("bold")
        expect(page.locator(".md table td").nth(1)).to_have_text("<img src=x>")
        assert page.locator("#detail img").count() == 0
        page.get_by_text("Technical details").click()
        expect(page.locator("table.events tr").first).to_be_visible()
        step("a run, formatted answer, events; HTML stays text")

        # An answer appears while it is still being written.
        run("typist", "one two three four five six seven eight")
        answer = page.locator("#partial .md")
        expect(answer).to_contain_text("one")
        assert "eight" not in answer.inner_text()
        expect(page.locator(".pagehead .pill")).to_have_text("Thinking")
        expect(page.locator(".pagehead .pill")).to_have_text("Done", timeout=15000)
        expect(page.locator(".md")).to_have_text("echo: one two three four five six seven eight")
        expect(page.locator("#partial")).to_have_count(0)
        step("the answer appears as it is written")

        run("writer", json.dumps({"path": "work/note.txt", "content": "from the page"}))
        expect(page.get_by_text("Allow this? Write a file")).to_be_visible()
        # Buttons that answer a question work only after a moment on screen.
        page.wait_for_timeout(1000)
        page.get_by_role("button", name="Approve").click()
        expect(page.locator(".pagehead .pill")).to_have_text("Done")
        assert open(work + "/note.txt").read() == "from the page"
        page.locator("details.tool summary").click()
        expect(page.locator("details.tool pre")).to_contain_text("Request:")
        step("approval, file written, tool details")

        # A finished run is read once, and a tab that cannot be seen asks for nothing.
        asked = []
        note = lambda request: asked.append(request.url)
        page.on("request", note)
        page.wait_for_timeout(3500)
        assert asked and not [u for u in asked if "/v1/executions/exec_" in u], asked
        page.evaluate('Object.defineProperty(document, "hidden", { configurable: true, get: () => true })')
        page.wait_for_timeout(500)
        asked.clear()
        page.wait_for_timeout(3500)
        assert not asked, asked
        page.evaluate("delete document.hidden")
        page.remove_listener("request", note)
        step("quiet when finished or hidden")

        # Workflows: build one with an approval step, run it, approve.
        page.goto(base + "#workflows")
        page.get_by_role("link", name="Build a workflow").click()
        page.get_by_placeholder("my-workflow").fill("check-flow")
        page.get_by_label("Agent", exact=True).select_option("echoer")
        page.get_by_label("Insert a value").first.select_option(label="workflow input")
        page.get_by_label("Kind of step to add").last.select_option("approval")
        page.get_by_role("button", name="+ Add step").last.click()
        page.locator(".step.approval textarea").fill("Continue? ")
        page.locator(".step.approval").get_by_label("Insert a value").select_option(label="answer of task1")
        page.get_by_role("button", name="Save workflow").click()
        expect(page.get_by_text("Saved, version 1")).to_be_visible()
        page.get_by_placeholder("Input for this run").fill("flow input")
        page.get_by_role("button", name="Run workflow").click()
        expect(page.locator(".step.approval pre")).to_contain_text("flow input")
        page.wait_for_timeout(1000)
        page.get_by_role("button", name="Approve").click()
        expect(page.locator(".pagehead .pill")).to_have_text("Done")
        page.get_by_role("link", name="Edit or run again").click()
        page.get_by_role("button", name="Delete").click()
        expect(page.get_by_role("link", name="Build a workflow")).to_be_visible()
        step("workflow built, run, approved, deleted")

        # A workflow with a branch, a loop, and an approval, built on the page.
        page.get_by_role("link", name="+ New workflow").click()
        page.get_by_placeholder("my-workflow").fill("tour")
        page.get_by_label("Agent", exact=True).first.select_option("echoer")
        page.locator(".step").first.locator("textarea").first.fill("urgent red\ngreen\nblue")
        add = lambda kind, scope=page: (scope.get_by_label("Kind of step to add").last.select_option(kind),
                                        scope.get_by_role("button", name="+ Add step").last.click())
        add("if_else")
        branch = page.locator(".step.if_else")
        branch.locator(".comparison input[type=text]").first.fill("{{steps.task1.output}}")
        branch.locator(".comparison input[type=text]").nth(1).fill("urgent")
        branch.get_by_label("Comparison").select_option("contains")
        branch.get_by_label("Kind of step to add").first.select_option("agent")
        branch.get_by_role("button", name="+ Add step").first.click()
        then = branch.locator(".block").first.locator(".step").first
        then.get_by_label("Agent", exact=True).select_option("echoer")
        then.locator("textarea").first.fill("escalate")
        add("for_each")
        each = page.locator(".step.for_each")
        each.locator("textarea").first.fill("{{steps.task1.output}}")
        add("agent", each)
        inner = each.locator(".block .step").first
        inner.get_by_label("Agent", exact=True).select_option("echoer")
        inner.locator("textarea").first.fill("paint {{vars.item}} number {{vars.item_index}}")
        add("approval")
        page.locator(".step.approval textarea").fill("Painted. Last: {{steps.task3.output}}")
        page.get_by_role("button", name="Save workflow").click()
        expect(page.get_by_text("Saved, version 1")).to_be_visible()
        # What was saved holds the blocks inside the steps.
        saved = page.evaluate("""async () => (await (await fetch("/v1/workflows", { headers: {
            Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } })).json()).workflows[0].steps""")
        assert [s["type"] for s in saved] == ["agent", "if_else", "for_each", "approval"], saved
        assert saved[1]["then"][0]["input"] == "escalate" and saved[1]["condition"]["all"][0]["op"] == "contains", saved
        assert saved[2]["body"][0]["agent"] == "echoer" and "else" not in saved[1], saved
        page.get_by_placeholder("Input for this run").fill("go")
        page.get_by_role("button", name="Run workflow").click()
        expect(page.locator(".step.approval pre")).to_contain_text("Painted. Last: echo: paint blue number 2")
        names = page.locator(".flow .stephead strong").all_inner_texts()
        assert names == ["task1", "task2", "task3", "task3", "task3", "approval1"], names
        expect(page.locator(".flow .stephead .muted").first).to_have_text("if1 then")
        page.wait_for_timeout(1000)
        page.get_by_role("button", name="Approve").click()
        expect(page.locator(".pagehead .pill").first).to_have_text("Done")
        page.get_by_text("Variables").click()
        expect(page.locator("table.events")).to_contain_text("item_index")
        page.get_by_role("link", name="Edit or run again").click()
        page.get_by_role("button", name="Delete").click()
        step("branch, loop, and approval built on the page and run")

        # A step that runs one tool of an agent, with no model.
        page.get_by_role("link", name="+ New workflow").click()
        page.get_by_placeholder("my-workflow").fill("tooled")
        page.get_by_label("Agent", exact=True).first.select_option("echoer")
        page.locator(".step").first.locator("textarea").first.fill("warm up")
        add("tool")
        tool = page.locator(".step.tool")
        tool.get_by_label("Agent", exact=True).select_option("assistant")
        tool.get_by_label("Tool", exact=True).select_option("read_file")
        tool.locator("textarea").fill('{"path": "work/note.txt"}')
        # Trying the step alone starts an ordinary run and saves nothing.
        tool.get_by_role("button", name="Try this step").click()
        tool.get_by_role("button", name="Run this step").click()
        expect(tool.get_by_text("Started. Open the run")).to_be_visible()
        tried = page.evaluate("""async () => (await (await fetch("/v1/executions", { headers: {
            Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } })).json()).executions
            .filter((x) => x.input === "Run the tool read_file").length""")
        assert tried == 1, tried
        tool.get_by_role("button", name="Try this step").click()
        tool.get_by_label("Tries again", exact=True).fill("2")
        tool.get_by_label("Pause between tries", exact=True).fill("5s")
        add("agent")
        expect(page.locator(".step.agent")).to_have_count(2)
        last = page.locator(".step.agent").last
        last.get_by_label("Agent", exact=True).select_option("echoer")
        last.locator("textarea").first.fill("it says: {{steps.tool1.output}}")
        page.get_by_role("button", name="+ Add a timer").click()
        timer = page.locator(".triggers .timer")
        timer.locator("input[type=text]").first.fill("45m")
        timer.get_by_label("Switched on").check()
        page.get_by_role("button", name="+ Add a timer").click()
        second = page.locator(".triggers .timer").nth(1)
        second.get_by_label("How often").select_option("cron")
        second.get_by_placeholder("0 9 * * MON-FRI").fill("0 9 * * MON-FRI")
        second.get_by_placeholder("this Mac's zone").fill("UTC")
        page.get_by_role("button", name="Save workflow").click()
        expect(page.get_by_text("Saved, version 1")).to_be_visible()
        triggers = page.evaluate("""async () => (await (await fetch("/v1/workflows", { headers: {
            Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } })).json()).workflows[0].triggers""")
        assert triggers == [{"id": "timer1", "type": "timer", "every": "45m", "enabled": True},
                            {"id": "timer2", "type": "timer", "cron": "0 9 * * MON-FRI", "zone": "UTC"}], triggers
        retry = page.evaluate("""async () => (await (await fetch("/v1/workflows", { headers: {
            Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } })).json()).workflows[0].steps
            .map((s) => s.retry || null)""")
        assert retry == [None, {"max": 2, "wait": "5s"}, None], retry
        expect(page.locator("#list")).to_contain_text("⏰")
        expect(page.locator(".timeractivity")).to_contain_text("timer1: next at")
        expect(page.locator(".timeractivity")).to_contain_text("timer2: switched off")
        expect(page.locator(".timeractivity")).to_contain_text("No timer has come due yet.")
        page.get_by_placeholder("Input for this run").fill("go")
        page.get_by_role("button", name="Run workflow").click()
        expect(page.locator(".pagehead .pill").first).to_have_text("Done")
        expect(page.locator(".flow .step").nth(1)).to_contain_text("from the page")
        expect(page.locator(".flow .step").nth(2)).to_contain_text("echo: it says: from the page")
        step("a tool step reads a file with no model")

        # A step that runs that workflow as a run of its own, and takes its answer.
        page.get_by_role("link", name="+ New workflow").click()
        page.get_by_placeholder("my-workflow").fill("wrapper")
        page.get_by_placeholder("who, topic").fill("who, topic")
        page.get_by_label("Minutes limit").fill("90")
        page.get_by_label("Tokens limit").fill("50000")
        page.get_by_label("Agent", exact=True).first.select_option("echoer")
        add("workflow")
        inner = page.locator(".step.workflow")
        inner.get_by_label("Workflow to run", exact=True).select_option("tooled")
        inner.locator("textarea").first.fill("{{input}}")
        page.get_by_role("button", name="Save workflow").click()
        expect(page.get_by_text("Saved, version 1")).to_be_visible()
        params = page.evaluate("""async () => (await (await fetch("/v1/workflows", { headers: {
            Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } })).json()).workflows
            .find((w) => w.name === "wrapper").params""")
        assert params == ["who", "topic"], params
        limits = page.evaluate("""async () => (await (await fetch("/v1/workflows", { headers: {
            Authorization: "Aether-Session " + sessionStorage.getItem("aether-session") } })).json()).workflows
            .find((w) => w.name === "wrapper").limits""")
        assert limits == {"max_minutes": 90, "max_tokens": 50000}, limits
        page.get_by_placeholder("Input for this run").fill("wrapped")
        page.get_by_role("button", name="Run workflow").click()
        expect(page.locator(".pagehead .pill").first).to_have_text("Done")
        expect(page.locator(".flow .step").nth(1)).to_contain_text("echo: it says: from the page")
        page.get_by_role("link", name="Open its run").click()
        expect(page.locator(".pagehead h1")).to_have_text("tooled")
        expect(page.get_by_text("Started by a step of")).to_be_visible()
        page.go_back()
        page.get_by_role("link", name="Edit or run again").click()

        # An earlier version can be read about and loaded back into the editor.
        page.locator(".step.workflow textarea").first.fill("{{input}} again")
        page.get_by_role("button", name="Save workflow").click()
        expect(page.get_by_text("Saved, version 2")).to_be_visible()
        page.get_by_text("Versions (2)").click()
        expect(page.locator(".versions")).to_contain_text("Changed subflow1 (input)")
        expect(page.locator(".versions")).to_contain_text("The first version.")
        page.get_by_role("button", name="Load into the editor").click()
        expect(page.get_by_text("Loaded version 1")).to_be_visible()
        expect(page.locator(".step.workflow textarea").first).to_have_value("{{input}}")

        # A workflow can be exported, duplicated, and imported. Timers come in off.
        with page.expect_download() as download:
            page.get_by_role("button", name="Export").click()
        exported = pathlib.Path(tempfile.mkdtemp()) / download.value.suggested_filename
        download.value.save_as(exported)
        data = json.loads(exported.read_text())
        assert download.value.suggested_filename == "wrapper.json" and data["name"] == "wrapper", data
        assert data["params"] == ["who", "topic"] and data["steps"][1]["workflow"] == "tooled", data
        assert all("enabled" not in t for t in data["triggers"]), data
        page.get_by_role("button", name="Duplicate").click()
        expect(page.get_by_text("A copy of wrapper")).to_be_visible()
        expect(page.get_by_placeholder("my-workflow")).to_have_value("wrapper-copy")
        page.set_input_files("input[type=file]", str(exported))
        expect(page.get_by_text("Imported wrapper.json")).to_be_visible()
        expect(page.get_by_placeholder("my-workflow")).to_have_value("wrapper")
        bad = exported.with_name("bad.json")
        bad.write_text('{"name": "x"}')
        page.set_input_files("input[type=file]", str(bad))
        expect(page.get_by_text("That file is not a workflow Aether can read")).to_be_visible()
        page.locator("#list a.item .title", has_text="wrapper").first.click()
        page.get_by_role("button", name="Delete").click()
        page.locator("#list a.item .title", has_text="tooled").first.click()
        page.get_by_role("button", name="Delete").click()
        step("a workflow step runs another workflow and shows its run")

        # Finding runs in the list, and cleaning up old ones.
        expect(page).to_have_url(base + "#workflows")
        page.goto(base + "#runs")
        expect(page.get_by_role("heading", name="New run")).to_be_visible()
        expect(page.locator("#list a.item[data-state]").first).to_be_visible()
        total = page.locator("#list a.item[data-state]").count()
        assert total >= 3, total
        page.get_by_label("Search the list").fill("zzz-nothing-has-this-text")
        expect(page.locator("#list a.item[data-state]:visible")).to_have_count(0)
        expect(page.get_by_text("Nothing matches.")).to_be_visible()
        page.get_by_label("Search the list").fill("")
        expect(page.locator("#list a.item[data-state]:visible")).to_have_count(total)
        page.get_by_label("Show").select_option("failed")
        shown = page.locator("#list a.item[data-state]:visible").count()
        assert shown < total, (shown, total)
        page.get_by_label("Show").select_option("all")
        expect(page.locator("#list a.item[data-state]:visible")).to_have_count(total)
        page.get_by_label("Days").fill("3650")
        page.get_by_role("button", name="Delete them…").click()
        expect(page.get_by_text("Nothing finished more than 3650 days ago.")).to_be_visible()
        step("runs can be searched, filtered, and cleaned up")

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
        step("Connections keeps typed text across refreshes")

        page.goto(base + "#agents")
        page.locator(".card", has_text="echoer").get_by_role("link", name="Details").click()
        page.get_by_role("button", name="Remove").click()
        expect(page.get_by_role("heading", name="Agents")).to_be_visible()
        expect(page.locator(".card h2", has_text="echoer")).to_have_count(0)
        step("removed an agent")
        browser.close()
    return problems


def main():
    # A short path: the socket inside it has a length limit.
    base = pathlib.Path(tempfile.mkdtemp(prefix="ae.", dir="/tmp")).resolve()
    daemon = None
    try:
        for name in ("home", "work"):
            (base / name).mkdir(mode=0o700)
        daemon, url = start(base)
        problems = check(url, str(base / "work"))
    finally:
        if daemon is not None:
            daemon.terminate()
            daemon.wait(timeout=30)
        shutil.rmtree(base, ignore_errors=True)
    if problems:
        sys.exit("the page reported errors:\n" + "\n".join(problems))
    print("every screen works")


if __name__ == "__main__":
    main()
