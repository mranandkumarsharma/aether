"""Creates demo agents and a workflow that exercise every feature.

Run through scripts/demo.sh, with aetherd running. Safe to run again. All files
the agents can touch are made up, in the demo folder.
"""

import argparse
import importlib.util
import os
import pathlib
import shutil
import subprocess
import sys

from aether import Agent

REPO = pathlib.Path(__file__).resolve().parents[2]
CLI = REPO / "bin" / "aether"
MCP_PACKAGE = "@modelcontextprotocol/server-filesystem@2.4.2"

TOOLS = '''"""Custom tools for the demo-python agent."""

import pathlib

from aether import tool

HERE = pathlib.Path(__file__).resolve().parent


@tool(read_only=True)
def word_count(text: str):
    """Count the words in a piece of text."""
    return len(text.split())


@tool
def add_reminder(text: str):
    """Save a one-line reminder for the user."""
    with open(HERE / "reminders.txt", "a") as reminders:
        reminders.write(" ".join(text.split()) + "\\n")
    return "saved"
'''


def write(path, text):
    """Creates a file once, so that your own changes are kept."""
    path.parent.mkdir(parents=True, exist_ok=True)
    if not path.exists():
        path.write_text(text)


def cli(*args):
    subprocess.run([str(CLI), *args], check=True, stdout=subprocess.DEVNULL)


def files(demo):
    write(demo / "notes/project.md", "# Project notes\n\n- Project name: Falcon.\n- Launch day: Tuesday.\n- Code word: pineapple.\n")
    write(demo / "notes/team.md", "# Team\n\n- Meetings are on Monday.\n- The meeting point is the blue lighthouse.\n")
    write(demo / "drafts/README.md", "Agents write here, only with your approval.\n")
    write(demo / "checks/check.sh", 'echo "running checks"\necho "3 checks passed, 0 failed"\n')
    write(demo / "tools/demo_tools.py", TOOLS)
    shutil.copytree(REPO / "examples/skills", demo / "skills", dirs_exist_ok=True)

    repo = demo / "repo"
    if not (repo / ".git").exists():
        write(repo / "plan.txt", "Step one: collect notes.\n")
        git = ["git", "-C", str(repo), "-c", "user.name=Demo", "-c", "user.email=demo@example.com", "-c", "commit.gpgsign=false"]
        subprocess.run(["git", "init", "-q", str(repo)], check=True)
        subprocess.run([*git, "add", "-A"], check=True)
        subprocess.run([*git, "commit", "-qm", "Add the first plan"], check=True)
        (repo / "plan.txt").write_text("Step one: collect notes.\nStep two: write the summary.\n")
        subprocess.run([*git, "commit", "-qam", "Add a second step to the plan"], check=True)


def mcp_server(demo):
    """Installs the official filesystem server and adds it. Returns False if it cannot."""
    node, npm = shutil.which("node"), shutil.which("npm")
    if not node or not npm:
        print("  MCP skipped: Node.js was not found")
        return False
    entry = demo / "mcp/node_modules/@modelcontextprotocol/server-filesystem/dist/index.js"
    if not entry.exists():
        print("  downloading the MCP filesystem server...")
        subprocess.run(
            [npm, "install", "--prefix", str(demo / "mcp"), "--ignore-scripts", "--no-audit", "--no-fund", MCP_PACKAGE],
            check=True,
            stdout=subprocess.DEVNULL,
        )
    cli(
        "mcp", "add", "demofiles",
        "-read-only", "list_allowed_directories",
        "-read-only", "list_directory",
        "-read-only", "read_text_file",
        "--", node, str(entry), str(demo / "notes"),
    )
    return True


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--model", default="groq:openai/gpt-oss-120b")
    parser.add_argument("--no-mcp", action="store_true", help="skip MCP (it downloads a package)")
    args = parser.parse_args()
    demo = pathlib.Path(os.environ.get("AETHER_DEMO") or pathlib.Path.home() / "aether-demo").resolve()

    print(f"Demo folder: {demo}")
    files(demo)
    notes, drafts, repo = demo / "notes", demo / "drafts", demo / "repo"

    def agent(name, **settings):
        Agent(name, args.model, **settings).register()
        print(f"  ready: {name}")

    agent("demo-reader", tools=["list_files", "read_file", "search_files"], allow=[notes],
          instructions="Answer from the files. Search before answering.")
    agent("demo-writer", tools=["list_files", "read_file", "write_file", "edit_file"],
          allow=[notes, drafts], allow_write=[drafts], instructions="Do what is asked using the tools.")
    agent("demo-memory", tools=["recall", "recall_runs", "remember"],
          instructions="Check memory before answering. Save a fact only when asked.")
    agent("demo-web", tools=["web_fetch"], allow_hosts=["example.com"])
    agent("demo-dev", tools=["git_log", "git_show", "run_command", "load_skill"], allow=[repo],
          commands={"checks": ["/bin/sh", "check.sh"]}, command_dir=demo / "checks", skills_dir=demo / "skills",
          instructions="Use the tools to answer. Load a skill when one fits.")

    spec = importlib.util.spec_from_file_location("demo_tools", demo / "tools/demo_tools.py")
    custom = importlib.util.module_from_spec(spec)
    sys.dont_write_bytecode = True
    spec.loader.exec_module(custom)
    agent("demo-python", tools=[custom.word_count, custom.add_reminder])

    if not args.no_mcp and mcp_server(demo):
        agent("demo-mcp", mcp=[f"demofiles/{tool}" for tool in
              ("list_allowed_directories", "list_directory", "read_text_file", "write_file")])

    cli("workflow", "add", str(REPO / "examples/demo/workflow.json"))
    print("  ready: workflow demo-summary")


if __name__ == "__main__":
    main()
