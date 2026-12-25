package toolkit

import (
	"fmt"
	"strings"
)

// Words reads a text argument, without control characters but new lines.
func Words(args Args, name string, max int, required bool) (string, error) {
	s := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, given(args, name)))
	switch {
	case required && s == "":
		return "", fmt.Errorf("%s is empty", name)
	case len([]rune(s)) > max:
		return "", fmt.Errorf("%s is longer than %d characters", name, max)
	}
	return s, nil
}

func given(args Args, name string) string {
	s, _ := args[name].(string)
	return s
}

// Whole reads a whole number from min to max; def if it is omitted.
func Whole(args Args, name string, def, min, max int) (int, error) {
	v, ok := args[name]
	if !ok || v == nil {
		if def == 0 {
			return 0, fmt.Errorf("%s is missing", name)
		}
		return def, nil
	}
	// The runtime gives a whole number as int64 once checked; a float64 is
	// taken too, if it is whole.
	var n int64
	switch x := v.(type) {
	case int64:
		n = x
	case float64:
		if x != float64(int64(x)) {
			return 0, fmt.Errorf("%s must be a whole number from %d to %d", name, min, max)
		}
		n = int64(x)
	default:
		return 0, fmt.Errorf("%s must be a whole number from %d to %d", name, min, max)
	}
	if n < int64(min) || n > int64(max) {
		return 0, fmt.Errorf("%s must be a whole number from %d to %d", name, min, max)
	}
	return int(n), nil
}
