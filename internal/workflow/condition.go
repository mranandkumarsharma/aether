package workflow

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Condition is a list of comparisons, all of which must hold or any of which
// may. It is not a language: text from a model cannot add anything to it.
type Condition struct {
	All []Comparison `json:"all,omitempty"`
	Any []Comparison `json:"any,omitempty"`
}

// Comparison compares two templates. Right is not used by is_empty and
// is_not_empty.
type Comparison struct {
	Left       string `json:"left"`
	Op         string `json:"op"`
	Right      string `json:"right,omitempty"`
	IgnoreCase bool   `json:"ignore_case,omitempty"`
}

const maxComparisons = 10

var comparisons = []string{
	"equals", "not_equals", "contains", "not_contains", "starts_with", "ends_with",
	"greater_than", "less_than", "is_empty", "is_not_empty",
}

func unary(op string) bool { return op == "is_empty" || op == "is_not_empty" }

// Eval decides the condition. It stops at the first comparison that settles it.
func (c *Condition) Eval(sc Scope) (bool, error) {
	list, wantAll := c.All, true
	if len(c.Any) > 0 {
		list, wantAll = c.Any, false
	}
	for _, cmp := range list {
		held, err := cmp.eval(sc)
		if err != nil {
			return false, err
		}
		if held != wantAll {
			return held, nil
		}
	}
	return wantAll, nil
}

func (c Comparison) eval(sc Scope) (bool, error) {
	left, err := sc.Render(c.Left)
	if err != nil {
		return false, err
	}
	right := ""
	if !unary(c.Op) {
		if right, err = sc.Render(c.Right); err != nil {
			return false, err
		}
	}
	if c.IgnoreCase {
		left, right = strings.ToLower(left), strings.ToLower(right)
	}
	switch c.Op {
	case "equals":
		return left == right, nil
	case "not_equals":
		return left != right, nil
	case "contains":
		return strings.Contains(left, right), nil
	case "not_contains":
		return !strings.Contains(left, right), nil
	case "starts_with":
		return strings.HasPrefix(left, right), nil
	case "ends_with":
		return strings.HasSuffix(left, right), nil
	case "is_empty":
		return strings.TrimSpace(left) == "", nil
	case "is_not_empty":
		return strings.TrimSpace(left) != "", nil
	case "greater_than", "less_than":
		a, err := number(left)
		if err != nil {
			return false, err
		}
		b, err := number(right)
		if err != nil {
			return false, err
		}
		if c.Op == "greater_than" {
			return a > b, nil
		}
		return a < b, nil
	}
	return false, fmt.Errorf("unknown comparison %q", c.Op)
}

func number(s string) (float64, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", truncate(s, 40))
	}
	return n, nil
}

// truncate shortens text for a message.
func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// check reports what is wrong with a condition, given what templates may use.
func (c *Condition) check(sc *scope) error {
	if c == nil || (len(c.All) == 0) == (len(c.Any) == 0) {
		return fmt.Errorf("a condition needs a list under all, or under any, and not both")
	}
	list := slices.Concat(c.All, c.Any)
	if len(list) > maxComparisons {
		return fmt.Errorf("a condition has at most %d comparisons", maxComparisons)
	}
	for _, cmp := range list {
		if !slices.Contains(comparisons, cmp.Op) {
			return fmt.Errorf("%q is not a comparison; use one of %s", cmp.Op, strings.Join(comparisons, ", "))
		}
		switch {
		case cmp.Left == "":
			return fmt.Errorf("a comparison needs something on its left side")
		case unary(cmp.Op) && cmp.Right != "":
			return fmt.Errorf("%s compares one thing, so it has no right side", cmp.Op)
		case !unary(cmp.Op) && cmp.Right == "" && cmp.Op != "equals" && cmp.Op != "not_equals":
			return fmt.Errorf("%s needs a right side", cmp.Op)
		}
		for _, t := range []string{cmp.Left, cmp.Right} {
			if err := sc.template(t); err != nil {
				return err
			}
		}
	}
	return nil
}
