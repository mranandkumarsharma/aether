// Package workflow is the workflow engine: definitions made of steps, which may
// hold other steps, and the runner that carries a run through them. Each agent
// step is an ordinary execution. A run's position, variables, and history are
// read from the store, so a restarted daemon carries on without repeating a
// step. See docs/design-workflows.md.
package workflow

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrInvalid  = errors.New("invalid workflow")
	ErrNotFound = errors.New("workflow not found")
	ErrConflict = errors.New("workflow state conflict")
	// ErrBusy means a trigger's last run is still going.
	ErrBusy = errors.New("the last run is still going")
)

// StepType says what a step does.
type StepType string

const (
	StepAgent StepType = "agent"
	// StepTool runs one tool of an agent, with no model.
	StepTool StepType = "tool"
	// StepWorkflow runs another workflow as a run of its own, and waits for it.
	StepWorkflow StepType = "workflow"
	StepApproval StepType = "approval"
	// StepAsk stops until a person answers a question; the answer becomes a variable.
	StepAsk StepType = "ask"
	// StepClassify has an agent put a text into one of the Options; StepExtract
	// has it take named Fields out of a text. Either fails when the answer is
	// not of that shape.
	StepClassify StepType = "classify"
	StepExtract  StepType = "extract"
	// StepParallel starts a run of each of its Branches at once, and waits
	// for all of them.
	StepParallel StepType = "parallel"
	// Control steps run inside the engine and touch nothing outside it.
	StepSetVariable StepType = "set_variable"
	// Data steps shape values without a model: pick takes a value out of JSON
	// by a Path, split makes a list of text, join makes text of a list, and
	// append adds a value to a list variable, such as one result of each pass
	// of a loop.
	StepPick   StepType = "pick"
	StepSplit  StepType = "split"
	StepJoin   StepType = "join"
	StepAppend StepType = "append"
	StepIfElse StepType = "if_else"
	// StepSwitch runs the steps of the case that matches a value.
	StepSwitch  StepType = "switch"
	StepForEach StepType = "for_each"
	StepWhile   StepType = "while"
	StepFail    StepType = "fail"
	// StepBreak leaves the innermost loop; StepContinue goes on to its next
	// pass. Both only inside a for_each or while.
	StepBreak    StepType = "break"
	StepContinue StepType = "continue"
	StepStop     StepType = "stop"
	// Waiting steps keep a run asleep until a time.
	StepSleepFor   StepType = "sleep_for"
	StepSleepUntil StepType = "sleep_until"
	// StepWaitFile sleeps until a file is at Path, a full path, looking every
	// few seconds, for at most Duration (an hour if empty).
	StepWaitFile StepType = "wait_file"
	// StepWaitURL watches a web page with an agent's web permission: once a
	// person approves the watch, it looks every Every, for at most Duration,
	// until the page changes, or holds Value if given.
	StepWaitURL StepType = "wait_url"
	// StepTogether runs its lanes at the same time, inside the run: its Body
	// holds only lane steps, and it is done when every lane is.
	StepTogether StepType = "together"
	// StepLane is one lane of a together step; its Body is the lane's steps.
	StepLane StepType = "lane"
)

// Step is one node of a definition. Which fields it uses depends on its type;
// the others must be empty.
type Step struct {
	ID   string   `json:"id"`
	Type StepType `json:"type"`

	// Agent is the name of the agent to run, and Input what to ask it. A tool
	// step names the agent whose permissions the tool is run with, the Tool, and
	// its Arguments: a JSON object whose text values may hold placeholders.
	Agent     string         `json:"agent,omitempty"`
	Input     string         `json:"input,omitempty"`
	Tool      string         `json:"tool,omitempty"`
	Arguments map[string]any `json:"arguments,omitempty"`
	// Workflow is the name of the workflow a workflow step runs, with Input as
	// the input of that run. With gives values for the variables that workflow
	// declares as params, written as text that may use placeholders, and Returns
	// names variables of that workflow to take back as variables of this one.
	Workflow string            `json:"workflow,omitempty"`
	With     map[string]string `json:"with,omitempty"`
	Returns  []string          `json:"returns,omitempty"`
	// Message is what an approval or ask step asks, or why a fail step stops
	// the run. Options, if given, are the answers an ask step accepts; without
	// them a person may answer in their own words.
	Message string `json:"message,omitempty"`
	// Approver names the account that answers an approval or ask step, as
	// well as the run's own account. Empty, the run's account or any admin.
	Approver string   `json:"approver,omitempty"`
	Options  []string `json:"options,omitempty"`
	// Fields are what an extract step takes out of its input, each kept as a
	// variable of that name. A classify step uses Agent, Input, Options, and
	// Name, the variable it keeps the kind in, if given.
	Fields []string `json:"fields,omitempty"`
	// Branches are the workflows a parallel step runs at once, each with an
	// input that may use placeholders.
	Branches []Branch `json:"branches,omitempty"`

	// Name, Value, and ValueType (text, number, boolean, or json) set a variable.
	// Name is also the variable an ask step keeps its answer in.
	Name      string `json:"name,omitempty"`
	Value     string `json:"value,omitempty"`
	ValueType string `json:"value_type,omitempty"`
	// Path is where a pick step looks in its JSON value, such as
	// customer.email or items.0.name. Separator splits or joins text: empty is
	// one item per line.
	Path      string `json:"path,omitempty"`
	Separator string `json:"separator,omitempty"`

	// Condition picks the branch of if_else and keeps while going.
	Condition *Condition `json:"condition,omitempty"`
	Then      []Step     `json:"then,omitempty"`
	Else      []Step     `json:"else,omitempty"`

	// Cases of a switch: the steps of the first case whose Match equals Value,
	// after placeholders and ignoring spaces at either end, run; Else runs if
	// no case matches. IgnoreCase compares without regard to capitals.
	Cases      []Case `json:"cases,omitempty"`
	IgnoreCase bool   `json:"ignore_case,omitempty"`

	// Items is the list for_each goes through, written as json or lines. Each
	// item is a variable named As, with its position in As_index.
	Items    string `json:"items,omitempty"`
	Format   string `json:"format,omitempty"`
	As       string `json:"as,omitempty"`
	MaxItems int    `json:"max_items,omitempty"`

	// Body repeats in for_each and while. A while never runs more than
	// MaxIterations times.
	Body          []Step `json:"body,omitempty"`
	MaxIterations int    `json:"max_iterations,omitempty"`

	// Every is how often a wait_url step looks at its page.
	Every string `json:"every,omitempty"`

	// Duration (such as 30m) or Until (a time in RFC 3339) sets how long a
	// waiting step sleeps.
	Duration string `json:"duration,omitempty"`
	Until    string `json:"until,omitempty"`

	// Undo runs if, after this step finished, the run fails with no handler:
	// the undo steps of every finished step run, the latest first, and then
	// the run ends failed. Agent, tool and workflow steps may have them.
	Undo []Step `json:"undo,omitempty"`

	// OnError runs if this step, or anything inside it that has no handler of
	// its own, fails. The variables error and error_step describe the failure,
	// and the run carries on after this step.
	OnError []Step `json:"on_error,omitempty"`

	// Retry makes an agent or tool step try again after a failure that could
	// not have changed anything.
	Retry *Retry `json:"retry,omitempty"`
}

// Step finds a step of the definition by its id, inside blocks too.
func (d Definition) Step(id string) (Step, bool) {
	var found *Step
	walk(d.Steps, func(s *Step) {
		if s.ID == id {
			found = s
		}
	})
	if found == nil {
		return Step{}, false
	}
	return *found, true
}

// Case is one branch of a switch: the value it matches, and its steps. A case
// with no steps does nothing, which is a way to say "this value is fine".
type Case struct {
	Match string `json:"match"`
	Steps []Step `json:"steps,omitempty"`
}

// Branch is one workflow a parallel step runs.
type Branch struct {
	Workflow string `json:"workflow"`
	Input    string `json:"input"`
}

// Retry says how often a failed step is tried again, and how long to wait
// between tries. A try is repeated only when the failed one made no tool call
// that was not read-only, so a retry never repeats a side effect.
type Retry struct {
	// Max is how many more tries follow the first, from 1 to 5.
	Max int `json:"max"`
	// Wait is the pause before each try, such as 30s. It is 10s if empty.
	Wait string `json:"wait,omitempty"`
}

// Definition is an immutable version of a workflow.
type Definition struct {
	ID       string
	Name     string
	Version  int
	Steps    []Step
	Triggers []Trigger
	// Params names the variables a run of this workflow may be given by a
	// workflow step that runs it. Each is an empty text unless given.
	Params []string
	// Limits stop a run that goes on too long or uses too much.
	Limits    Limits
	CreatedAt time.Time
}

type RunState string

// RunSummary is what counting runs needs of one workflow run.
type RunSummary struct {
	WorkflowID string
	State      RunState
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

const (
	RunRunning   RunState = "RUNNING"
	RunWaiting   RunState = "WAITING_FOR_APPROVAL"
	RunCompleted RunState = "COMPLETED"
	RunFailed    RunState = "FAILED"
	RunCancelled RunState = "CANCELLED"
)

func (s RunState) Terminal() bool {
	return s == RunCompleted || s == RunFailed || s == RunCancelled
}

// StepState is the state of one step record: one pass of a step through a run.
type StepState string

const (
	StepPending  StepState = "PENDING"
	StepRunning  StepState = "RUNNING"
	StepWaiting  StepState = "WAITING_FOR_APPROVAL"
	StepSleeping StepState = "SLEEPING"
	StepDone     StepState = "DONE"
	StepFailed   StepState = "FAILED"
)

type Run struct {
	ID         string
	WorkflowID string
	State      RunState
	Input      string
	Error      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	// TriggerID names the trigger that started the run. It is empty for a run
	// started by hand.
	TriggerID string
	// ParentRunID is the run whose workflow step started this one, and Depth
	// how many runs that makes above it; both are zero for a run of its own.
	ParentRunID string
	Depth       int
	// Version counts the changes made to the run, so that two writers cannot
	// both act on the same state.
	Version int
	// Poked counts what has made the run due, as read: the runner's update
	// of when it is next due holds only if nothing has since.
	Poked int64
	// Engine is where the run is in its definition.
	Engine State
}

// RunStep records one pass of a step through a run. A step inside a loop has a
// record for each pass.
type RunStep struct {
	// Position numbers the records of a run in the order they began.
	Position int
	ID       string
	Type     StepType
	// AgentID is fixed when the run starts.
	AgentID     string
	State       StepState
	ExecutionID string
	// Prompt is the input given to an agent, or the question put to a person.
	Prompt string
	Output string
	Error  string
	// Block says where in the definition this pass happened, such as
	// "files[2] › then".
	Block string
	// WakeAt is when a sleeping step resumes.
	WakeAt time.Time
	// StartedAt and FinishedAt are when the record was made, and when it was
	// first written done or failed; the store keeps them. Zero if unknown.
	StartedAt, FinishedAt time.Time
	// ChildRunID is the run a workflow step started; for a parallel step, the
	// runs it started, separated by commas.
	ChildRunID string
}

const (
	maxSteps     = 100
	maxDepth     = 5
	maxCases     = 20
	maxOptions   = 10
	maxOption    = 100
	maxAnswer    = 4000
	maxTemplate  = 16 << 10
	maxPrompt    = 256 << 10
	maxRunsInput = 256 << 10
	// maxPasses bounds the step records of one run, so a loop cannot fill the
	// database.
	maxPasses = 500

	// maxSubDepth is how many runs may sit inside one another.
	maxSubDepth = 3

	// maxParams bounds the params of a workflow, and the with and returns of a
	// step.
	maxParams = 16

	maxRetries       = 5
	minRetryWait     = time.Second
	maxRetryWait     = time.Hour
	defaultRetryWait = 10 * time.Second
)

// Limits bound one run of a workflow. Zero means no limit.
type Limits struct {
	// MaxMinutes is how long a run may last from when it starts, counting time
	// asleep or waiting for a person.
	MaxMinutes int `json:"max_minutes,omitempty"`
	// MaxTokens is how many tokens, input and output, the executions of the
	// run's own steps may use in all. Runs that its workflow steps start have
	// limits of their own. It is checked as the run is looked at, so a step in
	// progress may take it over before the run stops.
	MaxTokens int `json:"max_tokens,omitempty"`
	// OneAtATime makes later runs wait in line until the earlier ones have
	// finished: started by hand, by a webhook, a folder or another workflow.
	// Runs a workflow step starts do not wait, so none can wait for itself.
	OneAtATime bool `json:"one_at_a_time,omitempty"`
}

const (
	maxLimitMinutes = 7 * 24 * 60
	minLimitTokens  = 1000
	maxLimitTokens  = 10_000_000
)

func (l Limits) check() error {
	if l.MaxMinutes < 0 || l.MaxMinutes > maxLimitMinutes {
		return fmt.Errorf("max_minutes must be from 1 to %d, or 0 for no limit", maxLimitMinutes)
	}
	if l.MaxTokens != 0 && (l.MaxTokens < minLimitTokens || l.MaxTokens > maxLimitTokens) {
		return fmt.Errorf("max_tokens must be from %d to %d, or 0 for no limit", minLimitTokens, maxLimitTokens)
	}
	return nil
}

// WithLimits returns the definition with limits, which are checked.
func (d Definition) WithLimits(l Limits) (Definition, error) {
	if err := l.check(); err != nil {
		return d, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	d.Limits = l
	return d, nil
}

// Pause is how long to wait before a try.
func (r Retry) Pause() time.Duration {
	if d, err := time.ParseDuration(r.Wait); err == nil {
		return d
	}
	return defaultRetryWait
}

// ChildRuns are the runs a workflow or parallel step started.
func (s RunStep) ChildRuns() []string {
	if s.ChildRunID == "" {
		return nil
	}
	return strings.Split(s.ChildRunID, ",")
}
