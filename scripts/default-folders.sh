#!/bin/sh
# Creates the web page's default folders, with a few starter files. Existing
# folders are left exactly as they are.
set -eu
docs="$HOME/Documents"

# The folder agents read and, with your approval, change.
if [ ! -e "$docs/new_folder" ]; then
    mkdir -p "$docs/new_folder"
    printf '# Notes\n\nWrite anything you want your agent to know here.\n\n- Project: Aether, a runtime for AI agents.\n- Next review: Friday.\n' > "$docs/new_folder/notes.md"
    printf '# To do\n\n- [ ] Try creating an agent\n- [ ] Build a workflow\n- [ ] Approve a file change\n' > "$docs/new_folder/todo.md"
    printf '# Ideas\n\n- A daily summary of my notes.\n- An agent that tidies the to-do list.\n' > "$docs/new_folder/ideas.md"
    # A repository, so that the git history tools have something to read.
    if command -v git >/dev/null 2>&1; then
        git -C "$docs/new_folder" init -q
        git -C "$docs/new_folder" add -A
        git -C "$docs/new_folder" -c user.name=Aether -c user.email=aether@localhost -c commit.gpgsign=false \
            commit -qm "Add starter files"
    fi
fi

# Skills and commands are kept apart: agents may never change them.
if [ ! -e "$docs/new_folder_skills" ]; then
    mkdir -p "$docs/new_folder_skills/summarise"
    printf '# Summarise\n\nHow to summarise files for the user.\n\n1. Read the whole file first.\n2. Give at most five short points.\n3. End with anything still left to do.\n' > "$docs/new_folder_skills/summarise/SKILL.md"
fi
if [ ! -e "$docs/new_folder_commands" ]; then
    mkdir -p "$docs/new_folder_commands"
    printf '# Counts the words in your notes.\nwc -w ../new_folder/*.md\n' > "$docs/new_folder_commands/count.sh"
fi
