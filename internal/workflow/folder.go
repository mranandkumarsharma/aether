package workflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// maxFolderFiles is the most entries a watched folder may hold.
	maxFolderFiles = 5000
	// maxFolderStarts is the most runs a folder trigger starts each time it
	// looks; more new files wait for the next look.
	maxFolderStarts = 5
	// folderSettle is how long a new file must go unchanged before it counts,
	// so that one still being written or downloaded is not taken half done.
	folderSettle = 2 * time.Second
	// triggerOff marks a trigger that is switched off, so that switching it on
	// again starts from then: the files, mail or time there are.
	triggerOff = "off"
)

// A file in a watched folder.
type folderFile struct {
	name     string
	modified time.Time
}

// watch starts a run for each file that has appeared in a folder trigger's
// folder since it last looked. The files there when it is switched on, or
// when its folder or pattern changes, are left alone. Files that arrive while
// Aether is not running are picked up when it next looks.
func (r *Runner) watch(ctx context.Context, d Definition, t Trigger, now time.Time) error {
	key := TimerKey(d.Name, t.ID)
	timer, found, err := r.store.Timer(ctx, key)
	if err != nil {
		return err
	}
	if !t.Enabled {
		if found && timer.Spec != triggerOff {
			return r.store.RescheduleTimer(ctx, key, triggerOff, timer.Next)
		}
		return nil
	}
	if r.FolderCheck != nil {
		if err := r.FolderCheck(t.Folder); err != nil {
			r.troubled(ctx, key, now, "not watching: "+err.Error())
			return nil
		}
	}
	files, err := listFolder(t.Folder, t.Pattern)
	if err != nil {
		r.troubled(ctx, key, now, "could not look in the folder: "+err.Error())
		return nil
	}
	delete(r.trouble, key)
	if !found || timer.Spec != t.Spec() {
		names := make([]string, len(files))
		for i, f := range files {
			names[i] = f.name
		}
		if err := r.store.SetFolderSeen(ctx, key, names); err != nil {
			return err
		}
		if !found {
			err = r.store.StartTimer(ctx, key, t.Spec(), now)
		} else {
			err = r.store.RescheduleTimer(ctx, key, t.Spec(), now)
		}
		if err != nil {
			return err
		}
		r.note(ctx, key, TimerEvent{At: now, Outcome: TimerWatching, Detail: "began watching, leaving alone " + already(len(files))})
		return nil
	}

	seen, err := r.store.FolderSeen(ctx, key)
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(seen))
	for _, name := range seen {
		known[name] = true
	}
	// Files that are gone are forgotten, so one that comes back is new again.
	var keep []string
	// claimed is what has been seen, and grows as runs start.
	claimed := slices.Clone(seen)
	started := 0
	for _, f := range files {
		if known[f.name] {
			keep = append(keep, f.name)
			continue
		}
		if started == maxFolderStarts || time.Since(f.modified) < folderSettle {
			continue
		}
		started++
		// The start is recorded before the run is made: a crash may lose a
		// run, never start one twice.
		keep, claimed = append(keep, f.name), append(claimed, f.name)
		if err := r.store.SetFolderSeen(ctx, key, claimed); err != nil {
			return err
		}
		path := filepath.Join(t.Folder, f.name)
		run, err := StartRun(ctx, r.store, d, path)
		if err == nil {
			run.TriggerID = t.ID
			err = r.store.CreateRun(ctx, run)
		}
		if err != nil {
			r.note(ctx, key, TimerEvent{At: now, Outcome: TimerFailed, Detail: truncate(f.name+": "+err.Error(), 300)})
			continue
		}
		r.log.Info("a new file started a run", "workflow", d.Name, "file", f.name, "run", run.ID)
		r.note(ctx, key, TimerEvent{At: now, Outcome: TimerStarted, RunID: run.ID, Detail: truncate(f.name, 300)})
		if err := r.store.NoteTimerRun(ctx, key, run.ID); err != nil {
			return err
		}
	}
	if slices.Equal(keep, claimed) {
		return nil
	}
	return r.store.SetFolderSeen(ctx, key, keep)
}

// already says how many files a folder trigger found when it began watching.
func already(n int) string {
	switch n {
	case 0:
		return "nothing, as no matching file was there"
	case 1:
		return "the 1 matching file already there"
	}
	return fmt.Sprintf("the %d matching files already there", n)
}

// troubled records a folder trigger's problem the first time it is seen.
func (r *Runner) troubled(ctx context.Context, key string, now time.Time, problem string) {
	if r.trouble == nil {
		r.trouble = map[string]string{}
	}
	if r.trouble[key] == problem {
		return
	}
	r.trouble[key] = problem
	r.log.Warn("a folder trigger could not look", "trigger", key, "problem", problem)
	r.note(ctx, key, TimerEvent{At: now, Outcome: TimerWatching, Detail: truncate(problem, 300)})
}

// listFolder lists the files in a folder whose names match a pattern, ignoring
// capitals, sorted by name. Folders, links, hidden files, and the partial files
// browsers download into are left out.
func listFolder(folder, pattern string) ([]folderFile, error) {
	f, err := os.Open(folder)
	if err != nil {
		return nil, plainError(err)
	}
	defer f.Close()
	entries, err := f.ReadDir(maxFolderFiles + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, plainError(err)
	}
	if len(entries) > maxFolderFiles {
		return nil, fmt.Errorf("it holds more than %d entries", maxFolderFiles)
	}
	pattern = strings.ToLower(pattern)
	var out []folderFile
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || partial(name) {
			continue
		}
		if pattern != "" {
			if ok, _ := filepath.Match(pattern, strings.ToLower(name)); !ok {
				continue
			}
		}
		info, err := e.Info()
		if err != nil {
			continue // It went away while being looked at.
		}
		out = append(out, folderFile{name: name, modified: info.ModTime()})
	}
	slices.SortFunc(out, func(a, b folderFile) int { return strings.Compare(a.name, b.name) })
	return out, nil
}

// partial says whether a name is hidden, or a file still being downloaded or saved.
func partial(name string) bool {
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "~$") {
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".crdownload", ".download", ".part", ".partial", ".tmp":
		return true
	}
	return false
}

// plainError says what went wrong without repeating the path.
func plainError(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
