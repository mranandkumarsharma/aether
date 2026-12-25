package main

import (
	"aether/internal/search"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"aether/internal/accounts"
	"aether/internal/agent"
	"aether/internal/api"
	"aether/internal/audit"
	"aether/internal/docs"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/rules"
	"aether/internal/scheduler"
	"aether/internal/security"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
	"aether/internal/ui"
	"aether/internal/workflow"
)

// tenants holds, for every account other than the owner, its own data and its
// own workers: a database under users/NAME, an engine, a scheduler, and a
// workflow runner. Nothing of one account is reachable from another's.
type tenants struct {
	ctx       context.Context // Ends when the daemon stops.
	home      string
	people    *accounts.Store
	providers inference.Registry
	models    func(context.Context) []api.Model
	limits    execution.Limits
	most      int
	log       *slog.Logger
	// What every account's server shares with the owner's.
	sessions  *ui.Sessions
	address   string
	publicURL string
	tls       bool
	trail     *audit.Log
	// expireAfter is how long an approval may wait unanswered; 0 for ever.
	expireAfter time.Duration

	mu     sync.Mutex
	byName map[string]*tenant
	done   sync.WaitGroup
}

type tenant struct {
	server  *api.Server
	store   *sqlite.Store
	runtime *tools.Runtime
	stop    context.CancelFunc
	stopped sync.WaitGroup
}

func (t *tenants) dir(name string) string { return filepath.Join(t.home, "users", name) }

// get returns an account's server, starting its workers the first time. Only
// an enabled account other than the owner has one.
func (t *tenants) get(ctx context.Context, name string) (*api.Server, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if one, ok := t.byName[name]; ok {
		return one.server, nil
	}
	u, err := t.people.Get(ctx, name)
	if err != nil {
		return nil, err
	}
	if u.Name == accounts.Owner || u.Disabled {
		return nil, fmt.Errorf("account %q has no data of its own here", name)
	}
	if err := os.MkdirAll(t.dir(name), 0o700); err != nil {
		return nil, fmt.Errorf("create %s's folder: %w", name, err)
	}
	store, err := sqlite.Open(ctx, filepath.Join(t.dir(name), "aether.db"))
	if err != nil {
		return nil, err
	}
	// Every account's tools are kept out of all of Aether's data, not only its own.
	runtime, err := tools.New(t.home, store)
	if err != nil {
		store.Close()
		return nil, err
	}
	runtime.Servers, runtime.Secret = store, security.Keychain
	searchIndex := search.NewIndex(store, embedWith(t.providers))
	searchIndex.KeepGraphsIn(t.dir(name), 0)
	runtime.Index = searchIndex
	// The account's folders to search, kept in step; a member's only within
	// what an admin granted, checked at every scan.
	index := search.NewIndexer(store, t.log.With("account", name))
	index.Protected, index.Index = t.home, searchIndex
	index.Extract = docs.New(t.home).Text
	index.Allowed = func(folder string) error {
		g, err := t.grants(name)
		if err != nil || g == nil {
			return err
		}
		return g.AllowFolder(folder)
	}
	if os.Getenv("AETHER_TEST_MODELS") == "1" {
		runtime.Mac = testMac
	}
	runtime.Inbox = inbox()
	runtime.Report = reportTo(t.trail, name, t.log.With("account", name))
	// What the account's agents may reach is read afresh at each check, so an
	// admin's change applies at once, to agents made before too.
	runtime.Ceiling = func(a agent.Agent) error {
		g, err := t.grants(name)
		if err != nil || g == nil {
			return err
		}
		return g.Allow(a)
	}
	engine := execution.NewEngine(store, t.providers, runtime, t.limits)
	engine.UseRules(&rules.Matcher{Store: store, Builtin: runtime.Builtin})
	if err := engine.Recover(ctx); err != nil {
		runtime.Close()
		store.Close()
		return nil, err
	}
	log := t.log.With("account", name)
	sched := scheduler.New(engine, store, t.most, log)
	flows := workflow.NewRunner(store, engine, sched.Wake, log)
	sched.Finished = flows.Wake
	flows.Look = pageLooker(store, runtime)
	flows.Stop = stopWork(sched)
	// Mail is the Mac's own, read through the account's tools: an admin's.
	flows.Mail = func(ctx context.Context, from, subject string) (workflow.Inbox, error) {
		if g, err := t.grants(name); err != nil {
			return workflow.Inbox{}, err
		} else if g != nil {
			return workflow.Inbox{}, errors.New("mail triggers are for admins")
		}
		return mailReader(runtime)(ctx, from, subject)
	}
	flows.FolderCheck = func(folder string) error {
		g, err := t.grants(name)
		if err != nil || g == nil {
			return err
		}
		return g.AllowFolder(folder)
	}
	one := &tenant{store: store, runtime: runtime}
	one.server = &api.Server{
		Store: store, Engine: engine, Scheduler: sched, Providers: t.providers, Models: t.models, Tools: runtime, Log: log,
		Stop: t.ctx.Done(), Workflows: flows, Address: t.address, Sessions: t.sessions, Accounts: t.people,
		Account: name, PublicURL: t.publicURL, TLS: t.tls, Audit: t.trail, CaseStore: openCaseStore, Indexer: index,
		SearchIndex: searchIndex, Embedders: embedderCheck(t.providers),
	}
	work, stop := context.WithCancel(t.ctx)
	one.stop = stop
	expire := func(ctx context.Context) { expireApprovals(ctx, engine, sched.Wake, t.trail, name, t.expireAfter, log) }
	for _, run := range []func(context.Context){sched.Run, flows.Run, index.Run, expire} {
		one.stopped.Add(1)
		t.done.Add(1)
		go func() {
			defer t.done.Done()
			defer one.stopped.Done()
			run(work)
		}()
	}
	t.byName[name] = one
	log.Info("account started")
	return one.server, nil
}

// grants returns what an account's agents may reach: nil for an admin, whose
// agents grants do not limit; an error for an account that is disabled or gone.
func (t *tenants) grants(name string) (*accounts.Grants, error) {
	u, err := t.people.Get(context.Background(), name)
	if err != nil {
		return nil, err
	}
	if u.Disabled {
		return nil, errors.New("this account is disabled")
	}
	if u.Admin() {
		return nil, nil
	}
	return &u.Grants, nil
}

// changed follows an account that was added, changed, or removed: a disabled
// or removed account's workers stop, and a removed account's data is moved
// aside, so that a new account of the same name starts empty.
func (t *tenants) changed(name string) {
	ctx := context.Background()
	u, err := t.people.Get(ctx, name)
	removed := errors.Is(err, accounts.ErrNotFound)
	if err != nil && !removed {
		t.log.Error("read account", "account", name, "error", err)
		return
	}
	if !removed && !u.Disabled {
		return
	}
	t.stopOne(name)
	if removed {
		aside := filepath.Join(t.home, "users", ".removed", name+"-"+strconv.FormatInt(time.Now().Unix(), 10))
		if err := os.MkdirAll(filepath.Dir(aside), 0o700); err == nil {
			if err := os.Rename(t.dir(name), aside); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.log.Error("move a removed account's data aside", "account", name, "error", err)
			}
		}
	}
}

func (t *tenants) stopOne(name string) {
	t.mu.Lock()
	one, ok := t.byName[name]
	delete(t.byName, name)
	t.mu.Unlock()
	if !ok {
		return
	}
	one.stop()
	one.stopped.Wait()
	one.runtime.Close()
	one.store.Close()
	t.log.Info("account stopped", "account", name)
}

// startAll starts every enabled account that has data, so that its timers,
// folder watches, and queued runs go on without anyone signed in.
func (t *tenants) startAll(ctx context.Context) {
	all, err := t.people.List(ctx)
	if err != nil {
		t.log.Error("list accounts", "error", err)
		return
	}
	for _, u := range all {
		if u.Name == accounts.Owner || u.Disabled {
			continue
		}
		if _, err := os.Stat(t.dir(u.Name)); err != nil {
			continue
		}
		if _, err := t.get(ctx, u.Name); err != nil {
			t.log.Error("start account", "account", u.Name, "error", err)
		}
	}
}

// close stops every account's workers and closes its data, after the daemon's
// context ends.
func (t *tenants) close() {
	t.done.Wait()
	t.mu.Lock()
	defer t.mu.Unlock()
	for name, one := range t.byName {
		one.runtime.Close()
		one.store.Close()
		delete(t.byName, name)
	}
}

// reportTo records an account's tool calls in the audit log: which agent
// called which tool, and whether it ran, failed, or was refused.
func reportTo(trail *audit.Log, account string, log *slog.Logger) func(agent.Agent, string, bool, error) {
	return func(a agent.Agent, tool string, refused bool, err error) {
		e := audit.Event{Account: account, Actor: "agent " + a.Name, Action: audit.ToolRan, Detail: tool}
		switch {
		case refused:
			e.Action = audit.ToolRefused
		case err != nil:
			e.Action = audit.ToolFailed
		}
		if err != nil {
			e.Detail += ": " + err.Error()
		}
		if err := trail.Record(context.Background(), e); err != nil {
			log.Error("audit entry not recorded", "action", e.Action, "error", err)
		}
	}
}

// mailReader reads the inbox through an account's tools, for mail triggers.
// Only an admin's account may be given it.
func mailReader(runtime *tools.Runtime) func(ctx context.Context, from, subject string) (workflow.Inbox, error) {
	return func(ctx context.Context, from, subject string) (workflow.Inbox, error) {
		found, err := runtime.RecentMail(ctx, from, subject)
		out := workflow.Inbox{Box: found.Box, Mails: make([]workflow.Mail, len(found.Mails))}
		for i, m := range found.Mails {
			out.Mails[i] = workflow.Mail{ID: strconv.FormatUint(uint64(m.UID), 10), Received: m.Received.Local().Format("2006-01-02 15:04"),
				From: m.From, Subject: m.Subject}
		}
		return out, err
	}
}
