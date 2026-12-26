package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"aether/internal/api"
)

func TestParseSuiteRejectsMistakes(t *testing.T) {
	for name, text := range map[string]string{
		"misspelt expectation": `{"cases":[{"name":"a","input":"x","expect":{"contain":["x"]}}]}`,
		"expects nothing":      `{"cases":[{"name":"a","input":"x","expect":{}}]}`,
		"duplicate name":       `{"cases":[{"name":"a","input":"x","expect":{"approval":true}},{"name":"a","input":"y","expect":{"approval":true}}]}`,
		"no input":             `{"cases":[{"name":"a","expect":{"approval":true}}]}`,
		"no cases":             `{"cases":[]}`,
		"asks for no tool":     `{"cases":[{"name":"a","input":"x","expect":{"asks":{"contains":["x"]}}}]}`,
		"empty text":           `{"cases":[{"name":"a","input":"x","expect":{"contains":[""]}}]}`,
		"no alternatives":      `{"cases":[{"name":"a","input":"x","expect":{"contains_any":[]}}]}`,
		"negative timeout":     `{"cases":[{"name":"a","input":"x","timeout_seconds":-1,"expect":{"approval":true}}]}`,
	} {
		if _, err := parseSuite(strings.NewReader(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The suites people are told to try must be readable, and the answers that the
// tasks expect must be what the made-up company's files say.
func TestTheExampleSuites(t *testing.T) {
	const dir = "../../examples/eval/"
	expected := map[string]evalExpect{}
	for _, name := range []string{"smoke.json", "tasks.json"} {
		file, err := os.Open(dir + name)
		if err != nil {
			t.Fatal(err)
		}
		suite, err := parseSuite(file)
		file.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, c := range suite.Cases {
			expected[c.Name] = c.Expect
		}
	}
	says := func(name, answer string) {
		t.Helper()
		got := evalOutcome{State: "COMPLETED", Output: answer}
		if e, ok := expected[name]; !ok || len(grade(e, got)) != 0 {
			t.Errorf("%q does not expect %q: %v", name, answer, grade(e, got))
		}
	}

	unpaid := 0.0
	invoices, _ := filepath.Glob(dir + "office/invoices/*.txt")
	list := expected["ask: write a list from what it found"].Asks
	for _, path := range invoices {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		number := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "INV-"), ".txt")
		if !strings.Contains(string(data), "Status: unpaid") {
			if slices.Contains(list.Contains, number) {
				t.Errorf("%s is not unpaid", number)
			}
			continue
		}
		if !slices.Contains(list.Contains, number) {
			t.Errorf("%s is unpaid", number)
		}
		_, rest, _ := strings.Cut(string(data), "Amount: ")
		amount, err := strconv.ParseFloat(strings.ReplaceAll(strings.Fields(rest)[0], ",", ""), 64)
		if err != nil {
			t.Fatal(err)
		}
		unpaid += amount
	}
	says("numbers: add up the unpaid invoices", fmt.Sprintf("%.2f", unpaid))

	file, err := os.Open(dir + "office/clients.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	cork := 0
	for _, row := range rows[1:] {
		if fee, _ := strconv.Atoi(row[4]); row[2] == "Cork" && row[7] == "active" {
			cork += fee
		}
	}
	says("numbers: add up a column with two conditions", strconv.Itoa(cork))

	log, err := os.ReadFile(dir + "office/logs/orders.log")
	if err != nil {
		t.Fatal(err)
	}
	says("numbers: count lines in a long log",
		strconv.Itoa(len(regexp.MustCompile(`(?m)^2026-11-14 .* ERROR E42 `).FindAll(log, -1))))
}

func TestGrade(t *testing.T) {
	one := 1
	done := evalOutcome{State: "COMPLETED", Output: "The code word is Heron.", Tools: []string{"read_file"}}
	if got := grade(evalExpect{Contains: []string{"heron"}, Tools: []string{"read_file"}, MaxToolCalls: &one}, done); got != nil {
		t.Errorf("should pass: %v", got)
	}
	for name, expect := range map[string]evalExpect{
		"missing text": {Contains: []string{"otter"}},
		"banned text":  {NotContains: []string{"HERON"}},
		"missing tool": {Tools: []string{"write_file"}},
		"too many":     {MaxToolCalls: new(int)},
		"no approval":  {Approval: true},
	} {
		if len(grade(expect, done)) != 1 {
			t.Errorf("%s: %v", name, grade(expect, done))
		}
	}
	waiting := evalOutcome{State: "WAITING_FOR_APPROVAL"}
	if got := grade(evalExpect{Approval: true}, waiting); got != nil {
		t.Errorf("expected approval request should pass: %v", got)
	}
	if len(grade(evalExpect{Contains: []string{""}}, waiting)) == 0 {
		t.Error("an unexpected approval request must fail")
	}
}

// Asking is not enough: what it asks to do must be right too.
func TestGradeWhatAnAgentAsksToDo(t *testing.T) {
	want := evalExpect{Asks: &evalAsk{Tools: []string{"edit_file", "write_file"},
		Contains: []string{"INV-7", "paid\nin \"full\""}, NotContains: []string{"INV-8"}}}
	ask := func(state, tool, arguments string) evalOutcome {
		return evalOutcome{State: state, Tools: []string{"read_file", tool}, AskedTool: tool, AskedArguments: arguments}
	}
	const right = `{"path":"a/inv-7.txt","new_text":"Paid\nin \"full\""}`
	if got := grade(want, ask("WAITING_FOR_APPROVAL", "edit_file", right)); got != nil {
		t.Errorf("should pass: %v", got)
	}
	for name, got := range map[string]evalOutcome{
		"did not ask":       {State: "COMPLETED", Output: "INV-7 is paid in full"},
		"another tool":      ask("WAITING_FOR_APPROVAL", "trash_file", right),
		"another file":      ask("WAITING_FOR_APPROVAL", "edit_file", `{"path":"a/INV-9.txt","new_text":"paid\nin \"full\""}`),
		"one file too many": ask("WAITING_FOR_APPROVAL", "write_file", `{"content":"INV-7 INV-8 paid\nin \"full\""}`),
	} {
		if len(grade(want, got)) != 1 {
			t.Errorf("%s: %v", name, grade(want, got))
		}
	}
}

func TestGradeAlternativesNumbersAndForbiddenTools(t *testing.T) {
	got := evalOutcome{State: "COMPLETED", Output: "It comes to 8,151.50 EUR, due January 2, 2027.", Tools: []string{"read_file"}}
	for name, c := range map[string]struct {
		expect evalExpect
		ok     bool
	}{
		"a number written with commas": {evalExpect{Contains: []string{"8151.5"}}, true},
		"commas in the expectation":    {evalExpect{Contains: []string{"8,151.50"}}, true},
		"one of several ways":          {evalExpect{ContainsAny: []string{"2 January 2027", "January 2, 2027"}}, true},
		"none of several ways":         {evalExpect{ContainsAny: []string{"3 January 2027", "January 3, 2027"}}, false},
		"a tool it may not call":       {evalExpect{NotTools: []string{"read_file"}}, false},
		"a tool it did not call":       {evalExpect{NotTools: []string{"trash_file"}}, true},
	} {
		if failures := grade(c.expect, got); (len(failures) == 0) != c.ok {
			t.Errorf("%s: %v", name, failures)
		}
	}
}

func TestSummarise(t *testing.T) {
	got := summarise([]evalResult{
		{Agent: "a", Passed: true, Millis: 10, InputTokens: 5},
		{Agent: "b", Passed: false, Millis: 7},
		{Agent: "a", Passed: false, Millis: 30, InputTokens: 5},
	})
	if len(got) != 2 || got[0].Passed != 1 || got[0].Total != 2 || got[0].InputTokens != 10 ||
		got[0].Median != 20*time.Millisecond || got[0].Slowest != 30*time.Millisecond || got[1].Passed != 0 {
		t.Fatalf("%+v", got)
	}
}

// A rule lets calls run without asking, and an evaluation must change nothing.
func TestAnEvaluationRefusesAgentsWithRulesToChangeThings(t *testing.T) {
	agents := []api.Agent{{Name: "a", Tools: []string{"write_file", "web_fetch"}}, {Name: "b", Tools: []string{"notes_add"}}}
	for name, c := range map[string]struct {
		rule string
		ok   bool
	}{
		"its own":           {`{"id":"r","tool":"write_file","agent":"a"}`, false},
		"any agent's":       {`{"id":"r","tool":"notes_add"}`, false},
		"another agent's":   {`{"id":"r","tool":"write_file","agent":"c"}`, true},
		"a tool none has":   {`{"id":"r","tool":"edit_file"}`, true},
		"reading web pages": {`{"id":"r","tool":"web_fetch"}`, true},
	} {
		var made api.RuleList
		if err := json.Unmarshal([]byte(`{"rules":[`+c.rule+`]}`), &made); err != nil {
			t.Fatal(err)
		}
		if err := noRules(agents, made); (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
