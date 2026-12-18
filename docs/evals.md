# Evaluations

`aether eval` runs fixed tasks against agents and reports how often they
succeed, how long they take and how many tokens they use.

```bash
./bin/aether eval -agent helper -agent helper-gemini -repeat 3 -json report.json examples/eval/smoke.json
```

Each `-agent` runs every case; give two agents that differ only in model to
compare models. The command exits with 1 if any attempt fails, so it can gate a
change.

## Suite format

```json
{"cases": [{
  "name": "reads the code word",
  "input": "What is the code word?",
  "timeout_seconds": 60,
  "expect": {
    "contains": ["heron"],
    "not_contains": ["sorry"],
    "tools": ["read_file"],
    "max_tool_calls": 3,
    "approval": false
  }
}]}
```

Text matching ignores case. Unknown fields are rejected, so a typo cannot make a
case pass. Every case needs at least one expectation.

## Safety and cost

- Nothing is ever approved. A run that asks for approval is cancelled; set
  `"approval": true` when asking is the correct behaviour.
- Runs that exceed their time limit are cancelled.
- Each attempt is a real model call: cases × agents × repeats.
- Read-only tools an agent already holds are used as usual.
- The report holds verdicts and counts, not the model's answers.

## Limits

Grading is by text and tool use, not by a judging model. Durations include
queueing and are measured by the client, to within about 50 ms.
