# Evaluations

`aether eval` runs fixed tasks against agents and reports how often they
succeed, how long they take and how many tokens they use.

```bash
./bin/aether eval -agent helper -agent helper-gemini -repeat 3 -json report.json examples/eval/smoke.json
```

Each `-agent` runs every case; give two agents that differ only in model to
compare models. The command exits with 1 if any attempt fails, so it can gate a
change.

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
