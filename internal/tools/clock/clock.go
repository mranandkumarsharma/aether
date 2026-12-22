// Package clock implements current_time, since a model does not know the date.
package clock

import (
	"context"
	"errors"
	"time"

	"aether/internal/agent"
	"aether/internal/execution"
	"aether/internal/tools/toolkit"
)

const maxZoneName = 64

// Tools returns current_time.
func Tools() []toolkit.Tool {
	return []toolkit.Tool{{
		Name: "current_time", Version: "1", ReadOnly: true, Quiet: true,
		Description: "Today's date and the time now.",
		Params: []toolkit.Param{{Name: "timezone", Kind: "string",
			Description: "Such as Europe/London. Omit for the user's."}},
		Timeout: 5 * time.Second, MaxOutput: toolkit.MaxOutput, Run: now,
	}}
}

func now(_ context.Context, _ agent.Agent, args toolkit.Args, _ execution.Call) (string, error) {
	location := time.Local
	if zone, _ := args["timezone"].(string); zone != "" {
		var err error
		// LoadLocation itself refuses names that are paths.
		if location, err = time.LoadLocation(zone); err != nil || len(zone) > maxZoneName {
			return "", errors.New("unknown time zone; use a name such as Europe/London")
		}
	}
	t := time.Now().In(location)
	return t.Format("Monday, 2 January 2006, 15:04 MST (UTC-07:00)") + "\n" + t.Format(time.RFC3339), nil
}
