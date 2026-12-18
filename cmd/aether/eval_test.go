package main

import (
	"strings"
	"testing"
	"time"
)

func TestParseSuiteRejectsMistakes(t *testing.T) {
	for name, text := range map[string]string{
		"misspelt expectation": `{"cases":[{"name":"a","input":"x","expect":{"contain":["x"]}}]}`,
		"expects nothing":      `{"cases":[{"name":"a","input":"x","expect":{}}]}`,
		"duplicate name":       `{"cases":[{"name":"a","input":"x","expect":{"approval":true}},{"name":"a","input":"y","expect":{"approval":true}}]}`,
		"no input":             `{"cases":[{"name":"a","expect":{"approval":true}}]}`,
		"no cases":             `{"cases":[]}`,
		"negative timeout":     `{"cases":[{"name":"a","input":"x","timeout_seconds":-1,"expect":{"approval":true}}]}`,
	} {
		if _, err := parseSuite(strings.NewReader(text)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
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
