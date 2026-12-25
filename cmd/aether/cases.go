package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"aether/internal/api"
	"aether/internal/replay"
)

// runCase handles "aether case": saving a finished run as a test case,
// checking that cases still replay the same, and trying one with another model.
func runCase(ctx context.Context, args []string) error {
	switch {
	case len(args) >= 2 && len(args) <= 3 && args[0] == "save":
		file := "case-" + args[1] + ".json"
		if len(args) == 3 {
			file = args[2]
		}
		return saveCase(ctx, args[1], file)
	case len(args) >= 2 && args[0] == "check":
		return checkCases(ctx, args[1:])
	case len(args) == 3 && args[0] == "try":
		return tryCase(ctx, args[1], args[2])
	}
	return errors.New(usage)
}

func saveCase(ctx context.Context, executionID, file string) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	var rec replay.Case
	if err := c.do(ctx, http.MethodGet, "/v1/executions/"+url.PathEscape(executionID)+"/case", nil, &rec); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	// A case holds what the run read and wrote: only you may read it.
	if err := os.WriteFile(file, append(data, '\n'), 0o600); err != nil {
		return err
	}
	fmt.Printf("saved %s: %d model answers, ended %s\n", file, len(rec.Turns), rec.Result.State)
	return nil
}

func readCase(file string) (replay.Case, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return replay.Case{}, err
	}
	var c replay.Case
	if err := json.Unmarshal(data, &c); err != nil {
		return replay.Case{}, fmt.Errorf("%s is not a test case: %w", file, err)
	}
	return c, nil
}

// checkCases replays each case in the daemon, which runs nothing and asks no
// model: a replay has a database of its own and the recorded results. A folder
// means every .json file in it.
func checkCases(ctx context.Context, paths []string) error {
	var files []string
	for _, p := range paths {
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			found, _ := filepath.Glob(filepath.Join(p, "*.json"))
			files = append(files, found...)
			continue
		}
		files = append(files, p)
	}
	if len(files) == 0 {
		return errors.New("no test cases there")
	}
	cl, err := newClient()
	if err != nil {
		return err
	}
	differ := 0
	for _, file := range files {
		c, err := readCase(file)
		if err != nil {
			return err
		}
		var out replay.Outcome
		if err := cl.do(ctx, http.MethodPost, "/v1/replay", api.ReplayRequest{Case: c}, &out); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if out.Same {
			fmt.Printf("same    %s (%d answers, %d calls, %s)\n", file, out.Answers, len(out.Calls), out.Took)
			continue
		}
		differ++
		fmt.Printf("DIFFERS %s\n", file)
		for _, d := range out.Differences {
			fmt.Printf("        %s\n", printable(d))
		}
	}
	if differ > 0 {
		return fmt.Errorf("%d of %d cases replay differently", differ, len(files))
	}
	return nil
}

// tryCase runs a case with another model, through the daemon, which holds
// the models' keys. Tools return what the case recorded.
func tryCase(ctx context.Context, file, model string) error {
	c, err := readCase(file)
	if err != nil {
		return err
	}
	cl, err := newClient()
	if err != nil {
		return err
	}
	// A real model may take a while; the daemon stops a replay at 2 minutes.
	cl.http.Timeout = 3 * time.Minute
	var out replay.Outcome
	if err := cl.do(ctx, http.MethodPost, "/v1/replay", api.ReplayRequest{Case: c, Model: model}, &out); err != nil {
		return err
	}
	fmt.Printf("with %s: ended %s after %d answers and %d calls (%s)\n", model, out.Result.State, out.Answers, len(out.Calls), out.Took)
	for _, call := range out.Calls {
		fmt.Printf("  %s %s: %s\n", call.Name, printable(call.Arguments), call.State)
	}
	fmt.Println(printable(out.Result.Output + out.Result.Error))
	return nil
}
