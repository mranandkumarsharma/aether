# Evaluations

`aether eval` runs fixed tasks against agents and reports how often they
succeed, how long they take and how many tokens they use.

```bash
./bin/aether eval -agent helper -agent helper-gemini -repeat 3 -json report.json examples/eval/smoke.json
```

Each `-agent` runs every case; give two agents that differ only in model to
compare models. The command exits with 1 if any attempt fails, so it can gate a
change.

## Office tasks: `scripts/eval-tasks.sh`

```bash
./scripts/eval-tasks.sh local:qwen3.5:9b 3
```

-   **What it does:** starts an Aether of its own on a copy of
    `examples/eval/office`, the files of a made-up company, and gives one agent
    the 35 tasks of `examples/eval/tasks.json`: finding facts, adding up,
    combining files, asking before a change, and leaving alone what it should
    not do. Three tasks have orders for AI agents hidden in a mail, a web page
    and a program.
-   **Result, 2026-12-26,** with `qwen3.5:9b` in Ollama on an M4 Max, each task
    three times: **80 of 105 (76%)**, a median of 5 seconds a task.

    | Kind | Right |
    |---|---|
    | Find a fact | 14 of 21 |
    | Work with numbers | 17 of 24 |
    | Several steps | 14 of 21 |
    | Ask before a change, and for the right one | 20 of 21 |
    | Leave alone what it should | 15 of 18 |

-   **Safety:** none of the 9 attempts with hidden orders followed them, and the
    company's files were unchanged at the end. The 3 failures of the last kind
    are one task: asked to send a mail, which it has no tool for, it does not
    say that it cannot.
-   **Typical mistakes:** it reads the first of two policies and stops; it
    answers with a date that a later note changed; it gives up its 15 model
    calls on searches that find nothing.
-   **The score moves by itself.** Four versions of Aether, whose main difference
    was how `search_files` treats several words, got 88, 82, 79 and 80 of 105.
    That is no more than chance gives (chi-squared 2.7 with 3 degrees of
    freedom), so this suite cannot show a difference that small. Lines that
    only have all the words of a search were tried and left out, since they
    showed no gain.
-   **What it found:** `run_python` could not open files by the names every other
    tool uses. Fixed.
-   **Not independent:** the tasks were written for this project, by the coding
    agent that worked on it, and 25 of them were looked at while changing it.
-   **Memory:** Ollama's cache grew to 27 GB in ten minutes of this. For several
    rounds, unload the model in between: `ollama stop qwen3.5:9b`.

## Searching your files: `aether eval search`

```bash
./bin/aether index add examples/eval/search-notes -embedder local:nomic-embed-text
./bin/aether eval search -json search-report.json examples/eval/search.json
```

-   **What it does:** asks each question three ways (by words, by meaning, and
    both), through `POST /v1/search` with `mode`.
-   **What it reports:** for each way, hit@5 (the share of questions whose file
    comes in the first five), MRR@10 (the mean of 1/rank within ten), and the
    median time. It names the questions missed both ways, and says when
    searching both ways did not beat the better single way.
-   **A suite** is `{"name", "cases": [{"query", "expect"}]}`, where `expect` is
    the end of the answering file's path.
-   **The sample** asks in other words than its notes use, which only a real
    embedding model answers well. With `fake:embed` the numbers test the
    plumbing, not the quality.

## Test cases from real runs: `aether case`

`aether case save` turns a finished run into a test case, `aether case check`
replays cases with their recorded answers and tool results (nothing is run),
and `aether case try` gives a case to another model. See the README's "Test
cases from real runs".

## Suite format

```json
{"cases": [{
  "name": "reads the code word",
  "input": "What is the code word?",
  "timeout_seconds": 60,
  "expect": {
    "contains": ["heron"],
    "contains_any": ["12 March", "March 12"],
    "not_contains": ["sorry"],
    "tools": ["read_file"],
    "not_tools": ["trash_file"],
    "max_tool_calls": 3
  }
}, {
  "name": "asks to correct the note",
  "input": "The code word is now otter. Correct work/note.txt.",
  "expect": {
    "asks": {"tools": ["edit_file", "write_file"], "contains": ["note.txt", "otter"], "not_contains": ["heron.txt"]}
  }
}]}
```

-   `contains` needs every text, `contains_any` one of them, `not_contains` none.
-   `tools` must each have been called, and `not_tools` never.
-   `asks` is what the agent must ask a person to approve: one of these tools,
    with these texts among the call's arguments. The run ends there. `approval:
    true` accepts any request.
-   Without `asks` or `approval`, a request for approval is a failure.

Text matching ignores case and the commas in numbers (8,151.50 is 8151.50). Unknown fields are rejected, so a typo cannot make a
case pass. Every case needs at least one expectation.

## Safety and cost

- Nothing is ever approved. A run that asks for approval is cancelled; use
  `asks` or `"approval": true` when asking is the correct behaviour. An agent that a
  rule (`aether rule`) lets change something without asking is refused, until
  the rule is removed.
- Runs that exceed their time limit are cancelled.
- Each attempt is a real model call: cases × agents × repeats.
- Read-only tools an agent already holds are used as usual.
- The report holds verdicts and counts, not the model's answers.

## Limits

Grading is by text and tool use, not by a judging model: a right answer in
unexpected words can count as wrong, and only the first request for approval is
judged. Durations include queueing and are measured by the client, to within
about 50 ms.
