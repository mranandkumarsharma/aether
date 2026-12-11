package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"aether/internal/api"
)

// maintenanceTimeout allows for copying or compacting a large database.
const maintenanceTimeout = 2 * time.Minute

func backup(ctx context.Context, file string) error {
	path, err := filepath.Abs(file)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", file, err)
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	c.http.Timeout = maintenanceTimeout
	var done api.BackupRequest
	if err := c.do(ctx, http.MethodPost, "/v1/backups", api.BackupRequest{Path: path}, &done); err != nil {
		return err
	}
	fmt.Println("saved", printable(done.Path))
	return nil
}

// deleteHistory shows what would go, then asks unless -yes was given.
func deleteHistory(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("history delete", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	days := flags.Int("older-than", -1, "delete runs that finished at least this many days ago")
	yes := flags.Bool("yes", false, "do not ask")
	if err := flags.Parse(args); err != nil || flags.NArg() > 0 || *days < 0 {
		return errors.New("usage: aether history delete -older-than DAYS [-yes]")
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	c.http.Timeout = maintenanceTimeout
	remove := func(dryRun bool) (api.DeletedHistory, error) {
		var out api.DeletedHistory
		err := c.do(ctx, http.MethodPost, "/v1/history/delete",
			api.DeleteHistoryRequest{OlderThanDays: days, DryRun: dryRun}, &out)
		return out, err
	}
	found, err := remove(true)
	if err != nil {
		return err
	}
	if found.Executions+found.WorkflowRuns == 0 {
		fmt.Println("nothing to delete")
		return nil
	}
	summary := fmt.Sprintf("%d runs and %d workflow runs that finished %d or more days ago",
		found.Executions, found.WorkflowRuns, *days)
	if !*yes {
		info, err := os.Stdin.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice == 0 {
			return fmt.Errorf("would delete %s; add -yes to do it", summary)
		}
		question := "Delete " + summary + "? This cannot be undone. [y/N] "
		if ask(ctx, bufio.NewReader(os.Stdin), question) != "approve" {
			return errors.New("nothing was deleted")
		}
	}
	gone, err := remove(false)
	if err != nil {
		return err
	}
	fmt.Printf("deleted %d runs and %d workflow runs\n", gone.Executions, gone.WorkflowRuns)
	return nil
}
