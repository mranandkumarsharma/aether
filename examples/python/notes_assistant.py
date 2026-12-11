"""An agent with two custom tools. Run from the repository root, with aetherd
running:

    PYTHONPATH=sdk/python python3.12 examples/python/notes_assistant.py
"""

import pathlib
import sys

from aether import Agent, ToolError, tool

EXAMPLES = pathlib.Path(__file__).resolve().parent.parent


@tool(read_only=True)
def search_notes(query: str):
    """Search the user's notes for lines containing a word or phrase."""
    matches = [
        line
        for note in sorted((EXAMPLES / "notes").glob("*.md"))
        for line in note.read_text().splitlines()
        if query.lower() in line.lower()
    ]
    return "\n".join(matches) or "no matches"


@tool
def add_reminder(text: str):
    """Save a reminder for the user."""
    if "\n" in text:
        # ToolError means that nothing changed, so there is nothing to check.
        raise ToolError("a reminder must be one line")
    with open(EXAMPLES / "drafts" / "reminders.txt", "a") as reminders:
        reminders.write(text + "\n")
    return "saved"


agent = Agent(
    name="notes-assistant",
    model="groq:openai/gpt-oss-120b",
    instructions="Answer from the user's notes. Search before answering.",
    tools=[search_notes, add_reminder],
)

# The guard matters: the daemon imports this file to run the tools.
if __name__ == "__main__":
    question = " ".join(sys.argv[1:]) or "What is the code word? Remind me of it."
    print(agent.run(question).output)
