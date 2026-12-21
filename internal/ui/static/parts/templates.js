// Starting points for a new workflow. Each makes a definition, as the daemon
// keeps one, with the agent given in every agent step; its triggers are off
// until switched on. Nothing here is saved until you save it.

const agentStep = (id, agent, input) => ({ id, type: "agent", agent, input });

export const TEMPLATES = [
  {
    key: "folder-summary", icon: "folder", title: "Summarise new files",
    about: "When a file lands in a folder, an agent reads it and writes a summary.",
    make: (agent) => ({
      name: "summarise-new-files", params: [], limits: {},
      triggers: [{ id: "folder1", type: "folder", folder: "~/Documents/new_folder", pattern: "*.txt" }],
      steps: [agentStep("summary", agent, "Read the file at {{input}} and summarise it in five bullet points.")],
    }),
  },
  {
    key: "morning-brief", icon: "clock", title: "Weekday morning brief",
    about: "Every weekday at 9, an agent writes the day's brief.",
    make: (agent) => ({
      name: "morning-brief", params: [], limits: {},
      triggers: [{ id: "timer1", type: "timer", cron: "0 9 * * MON-FRI" }],
      steps: [agentStep("brief", agent, "Write a short brief for today: what to look at first, and why.")],
    }),
  },
  {
    key: "draft-approve-act", icon: "approval", title: "Draft, approve, then act",
    about: "An agent drafts; you approve the draft; then it carries it out.",
    make: (agent) => ({
      name: "draft-then-act", params: [], limits: {}, triggers: [],
      steps: [
        agentStep("draft", agent, "Draft a plan for: {{input}}"),
        { id: "approval1", type: "approval", message: "Go ahead with this plan?\n\n{{steps.draft.output}}" },
        agentStep("act", agent, "Carry out this plan: {{steps.draft.output}}"),
      ],
    }),
  },
  {
    key: "triage", icon: "switch", title: "Sort requests by kind",
    about: "An agent names the kind of a request; each kind goes its own way.",
    make: (agent) => ({
      name: "triage", params: [], limits: {}, triggers: [],
      steps: [
        agentStep("kind", agent, "Answer with one word, bug, question, or other, for: {{input}}"),
        { id: "switch1", type: "switch", value: "{{steps.kind.output}}", ignore_case: true, cases: [
          { match: "bug", steps: [agentStep("bug", agent, "Write a bug report for: {{input}}")] },
          { match: "question", steps: [agentStep("answer", agent, "Answer this question: {{input}}")] },
        ] },
      ],
    }),
  },
  {
    key: "ask-first", icon: "ask", title: "Ask me, then go on",
    about: "The run asks you a question and uses your answer in later steps.",
    make: (agent) => ({
      name: "ask-first", params: [], limits: {}, triggers: [],
      steps: [
        { id: "ask1", type: "ask", message: "Which tone should it use?", options: ["formal", "friendly"], name: "tone" },
        agentStep("write", agent, "Write a {{vars.tone}} reply to: {{input}}"),
      ],
    }),
  },
  {
    key: "webhook-reply", icon: "webhook", title: "Answer a webhook",
    about: "A program on this Mac posts text; an agent answers it.",
    make: (agent) => ({
      name: "webhook-reply", params: [], limits: {},
      triggers: [{ id: "hook1", type: "webhook" }],
      steps: [agentStep("reply", agent, "Reply to: {{input}}")],
    }),
  },
];
