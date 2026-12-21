package workflow

// Category groups step types by how they behave.
type Category string

const (
	// CategoryTrigger starts a run.
	CategoryTrigger Category = "trigger"
	// CategoryAction does work outside the engine.
	CategoryAction Category = "action"
	// CategoryControl decides what happens next, and touches nothing else.
	CategoryControl Category = "control"
	// CategoryBlocking holds a run until something happens.
	CategoryBlocking Category = "blocking"
)

// Kind describes a step type, for the builder and for documentation.
type Kind struct {
	Type        StepType `json:"type"`
	Category    Category `json:"category"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
}

var kinds = []Kind{
	{TriggerManual, CategoryTrigger, "By hand", "Start a run from the page, the command line, or the API. Every workflow can be."},
	{TriggerTimer, CategoryTrigger, "Timer", "Start a run every so often while Aether is running. Switched off until you turn it on."},
	{StepAgent, CategoryAction, "Run an agent", "Give an agent a task. Its answer is {{steps.ID.output}}."},
	{StepTool, CategoryAction, "Run a tool", "Run one tool of an agent with fixed arguments and no model. The agent's permissions and approvals apply."},
	{StepClassify, CategoryAction, "Classify with AI", "An agent puts a text into one of the kinds you list, such as bug, question, other. The kind is {{steps.ID.output}}, and {{vars.NAME}} if named."},
	{StepExtract, CategoryAction, "Extract with AI", "An agent takes the fields you name out of a text, such as name, email, date. Each is {{vars.FIELD}}; all of them, as JSON, are {{steps.ID.output}}."},
	{StepParallel, CategoryAction, "Run in parallel", "Run several workflows at once, each with its own input, and wait for all. Their answers, as a JSON list, are {{steps.ID.output}}; if one fails, the others are stopped."},
	{StepWorkflow, CategoryAction, "Run a workflow", "Run another workflow with an input, and wait for it. Its last answer is {{steps.ID.output}}."},
	{StepSetVariable, CategoryControl, "Set a variable", "Keep a value for later steps, as {{vars.NAME}}."},
	{StepPick, CategoryControl, "Pick from JSON", "Take one value out of JSON, such as a web reply, by a path such as customer.email or items.0.name. It is {{vars.NAME}}."},
	{StepSplit, CategoryControl, "Split into a list", "Make a list of text, one item per line or split at a separator such as a comma, for a For each."},
	{StepJoin, CategoryControl, "Join into text", "Make text of a list, one item per line or joined with a separator."},
	{StepAppend, CategoryControl, "Add to a list", "Add a value to a list variable, such as each pass's answer in a loop, to use all of them after."},
	{StepIfElse, CategoryControl, "If / else", "Run one list of steps or another, depending on a condition."},
	{StepSwitch, CategoryControl, "Switch", "Run the steps of the case that matches a value, such as an answer's first word; otherwise run the default steps."},
	{StepForEach, CategoryControl, "For each", "Repeat steps for every item of a list."},
	{StepWhile, CategoryControl, "While", "Repeat steps while a condition holds, up to a limit."},
	{StepBreak, CategoryControl, "Leave the loop", "Inside a For each or While: stop repeating and go on after the loop."},
	{StepContinue, CategoryControl, "Next pass", "Inside a For each or While: skip the rest of this pass and go on with the next item."},
	{StepFail, CategoryControl, "Fail", "Stop the run with a message, unless an error handler catches it."},
	{StepStop, CategoryControl, "Stop", "End the run successfully now."},
	{StepApproval, CategoryBlocking, "Ask for approval", "Stop until a person approves or denies. Its answer is {{steps.ID.output}}, approved or denied; give it If denied steps to go on differently when denied, or the run stops."},
	{StepAsk, CategoryBlocking, "Ask a person", "Stop until a person answers a question, in their own words or by picking an answer. The answer is {{vars.NAME}}."},
	{StepSleepFor, CategoryBlocking, "Wait for a time", "Sleep for a duration, such as 30m."},
	{StepTogether, CategoryControl, "Do at the same time", "Run two or more lanes of steps at once, inside this run; it goes on when every lane is done. If one lane fails, the others stop starting steps."},
	{StepLane, CategoryControl, "Lane", "One lane of a Do at the same time step: steps that run one after another, beside the other lanes."},
	{StepWaitURL, CategoryBlocking, "Wait for a web page", "Watch a page with an agent's web permission until it changes, or shows some text. You approve the watch once; it looks every so often, for up to a time you set. The page's text is {{steps.ID.output}}."},
	{StepWaitFile, CategoryBlocking, "Wait for a file", "Sleep until a file appears at a path, such as a download or an export, looking every few seconds, for up to a time you set. The path is {{steps.ID.output}}."},
	{StepSleepUntil, CategoryBlocking, "Wait until", "Sleep until a date and time."},
}

// Kinds lists every step type.
func Kinds() []Kind { return append([]Kind(nil), kinds...) }

// TriggerManual is how every workflow can be started. It is not set up.
const TriggerManual StepType = "manual"

func known(t StepType) bool {
	for _, k := range kinds {
		if k.Type == t && k.Category != CategoryTrigger {
			return true
		}
	}
	return false
}
