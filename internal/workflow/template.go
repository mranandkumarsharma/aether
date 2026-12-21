package workflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	name        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	variable    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	segment     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	placeholder = regexp.MustCompile(`\{\{[^{}]*\}\}`)
)

// reference is what a placeholder names: the run's input, an agent step's
// answer, or a variable, with a path into it if the variable holds JSON.
type reference struct {
	kind string // "input", "now", "step", or "var"
	name string
	path []string
}

func parseReference(p string) (reference, error) {
	inner := strings.TrimSpace(p[2 : len(p)-2])
	parts := strings.Split(inner, ".")
	switch {
	case inner == "input":
		return reference{kind: "input"}, nil
	case inner == "now":
		return reference{kind: "now"}, nil
	case len(parts) == 3 && parts[0] == "steps" && parts[2] == "output" && name.MatchString(parts[1]):
		return reference{kind: "step", name: parts[1]}, nil
	case len(parts) >= 2 && parts[0] == "vars" && variable.MatchString(parts[1]):
		for _, s := range parts[2:] {
			if !segment.MatchString(s) {
				return reference{}, fmt.Errorf("%s is not a valid reference", p)
			}
		}
		return reference{kind: "var", name: parts[1], path: parts[2:]}, nil
	}
	return reference{}, fmt.Errorf("%s must be {{input}}, {{now}}, {{steps.ID.output}}, or {{vars.NAME}}", p)
}

// Scope is what a template may use while a run is being carried out.
type Scope struct {
	Input string
	// Now is when the step starts, in this Mac's zone, for {{now}}.
	Now  time.Time
	Vars map[string]json.RawMessage
	// Output returns an agent step's latest answer.
	Output func(stepID string) (string, bool)
}

// Render fills a template once. Text that was substituted is never expanded.
func (sc Scope) Render(template string) (string, error) {
	var out strings.Builder
	last := 0
	for _, at := range placeholder.FindAllStringIndex(template, -1) {
		out.WriteString(template[last:at[0]])
		last = at[1]
		ref, err := parseReference(template[at[0]:at[1]])
		if err != nil {
			return "", err
		}
		text, err := sc.resolve(ref)
		if err != nil {
			return "", err
		}
		out.WriteString(text)
	}
	out.WriteString(template[last:])
	return out.String(), nil
}

func (sc Scope) resolve(ref reference) (string, error) {
	switch ref.kind {
	case "input":
		return sc.Input, nil
	case "now":
		// Such as 2026-12-22 09:30 Tuesday: plain for people and models alike.
		return sc.Now.Local().Format("2006-01-02 15:04 Monday"), nil
	case "step":
		if text, ok := sc.Output(ref.name); ok {
			return text, nil
		}
		return "", fmt.Errorf("step %q has not produced an answer", ref.name)
	}
	raw, ok := sc.Vars[ref.name]
	if !ok {
		return "", fmt.Errorf("variable %q is not set", ref.name)
	}
	return jsonText(raw, ref.path, ref.name)
}

// jsonText reads a path of a JSON value as text.
func jsonText(raw json.RawMessage, path []string, label string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return "", fmt.Errorf("variable %q is damaged", label)
	}
	for _, s := range path {
		switch v := value.(type) {
		case map[string]any:
			next, ok := v[s]
			if !ok {
				return "", fmt.Errorf("%s has no %q", label, s)
			}
			value = next
		case []any:
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 || n >= len(v) {
				return "", fmt.Errorf("%s has no item %q", label, s)
			}
			value = v[n]
		default:
			return "", fmt.Errorf("%s has nothing at %q", label, s)
		}
		label += "." + s
	}
	switch v := value.(type) {
	case string:
		return v, nil
	case json.Number:
		return v.String(), nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("%s cannot be shown", label)
	}
	return string(data), nil
}
