package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// interpreter is a shell script standing in for Python: it ignores its
// arguments and runs body, replying on descriptor 3 like the real worker.
func interpreter(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "python")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func run(t *testing.T, body string, timeout time.Duration) (string, *Error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	output, err := Run(ctx, interpreter(t, body), Request{Module: "/tmp/m.py", SDKPath: "/tmp"}, nil)
	if err == nil {
		return output, nil
	}
	var failure *Error
	if !errors.As(err, &failure) {
		t.Fatalf("err = %v", err)
	}
	return output, failure
}

const started = `echo '{"event":"started"}' >&3` + "\n"

func TestOutcomes(t *testing.T) {
	cases := map[string]struct {
		body       string
		output     string
		message    string
		mayHaveRun bool
	}{
		"success":              {started + `echo '{"outcome":"ok","output":"done"}' >&3`, "done", "", false},
		"noise on stdout":      {"echo junk\n" + `echo '{"outcome":"ok","output":"x"}' >&3`, "x", "", false},
		"reported failure":     {started + `echo '{"outcome":"failed","error":"no"}' >&3`, "", "no", false},
		"error before start":   {`echo '{"outcome":"error","error":"bad"}' >&3`, "", "bad", false},
		"error after start":    {started + `echo '{"outcome":"error","error":"bad"}' >&3`, "", "bad", true},
		"exit before start":    {"exit 1", "", "without a result", false},
		"exit after start":     {started + "exit 1", "", "without a result", true},
		"garbage then nothing": {"echo not-json >&3", "", "without a result", false},
		"oversized reply":      {started + "head -c 400000 /dev/zero >&3", "", "without a result", true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			output, failure := run(t, c.body, 10*time.Second)
			if c.message == "" {
				if failure != nil || output != c.output {
					t.Fatalf("output = %q, err = %v", output, failure)
				}
				return
			}
			if failure == nil || !strings.Contains(failure.Message, c.message) || failure.MayHaveRun != c.mayHaveRun {
				t.Fatalf("failure = %+v", failure)
			}
		})
	}
}

// A timeout must return promptly even when a child holds the pipe open, and
// must remember whether the function had started.
func TestTimeout(t *testing.T) {
	for _, mayHaveRun := range []bool{false, true} {
		body := "sleep 30 & sleep 30"
		if mayHaveRun {
			body = started + body
		}
		begin := time.Now()
		// Long enough for a new script to pass the system's first-launch check.
		_, failure := run(t, body, 4*time.Second)
		if failure == nil || !strings.Contains(failure.Message, "ran out of time") || failure.MayHaveRun != mayHaveRun {
			t.Fatalf("failure = %+v", failure)
		}
		if time.Since(begin) > 12*time.Second {
			t.Fatal("did not stop the process group")
		}
	}
}

func TestEnvironmentExcludesDaemonSecrets(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "secret-value")
	output, failure := run(t, `echo "{\"outcome\":\"ok\",\"output\":\"[$GEMINI_API_KEY]\"}" >&3`, 10*time.Second)
	if failure != nil || output != "[]" {
		t.Fatalf("output = %q, err = %v", output, failure)
	}
}

func TestMissingInterpreter(t *testing.T) {
	_, err := Run(context.Background(), "/no/such/python", Request{Module: "/tmp/m.py"}, nil)
	var failure *Error
	if !errors.As(err, &failure) || failure.MayHaveRun {
		t.Fatalf("err = %v", err)
	}
}
