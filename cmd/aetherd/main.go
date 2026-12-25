// Command aetherd is the Aether daemon. It supports macOS.
package main

import (
	"aether/internal/replay"
	"aether/internal/search"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"aether/internal/accounts"
	"aether/internal/agent"
	"aether/internal/api"
	"aether/internal/attention"
	"aether/internal/audit"
	"aether/internal/config"
	"aether/internal/docs"
	"aether/internal/execution"
	"aether/internal/inference"
	"aether/internal/inference/fake"
	"aether/internal/inference/gemini"
	"aether/internal/inference/groq"
	"aether/internal/rules"
	"aether/internal/scheduler"
	"aether/internal/security"
	"aether/internal/storage/sqlite"
	"aether/internal/tools"
	"aether/internal/tools/notify"
	"aether/internal/ui"
	"aether/internal/workflow"
)

const shutdownTimeout = 5 * time.Second

// attentionEvery is how often the daemon looks for things waiting for a person.
const attentionEvery = 10 * time.Second

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("daemon stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	maxConcurrent := flag.Int("max-concurrent", 3, "maximum executions running at once")
	expireAfter := flag.Duration("approval-expiry", time.Hour, "deny an approval left unanswered this long; 0 to wait for ever")
	notifyMe := flag.Bool("notify", false, "show a notification when something is waiting for you (macOS)")
	localURL := flag.String("local", defaultLocal(), "address of an OpenAI-format model server on this Mac, such as Ollama's; empty for none")
	limits := execution.DefaultLimits()
	flag.DurationVar(&limits.MaxDuration, "max-duration", limits.MaxDuration, "maximum duration of one execution")
	flag.IntVar(&limits.MaxTokens, "max-tokens", limits.MaxTokens, "tokens one execution may use, input and output; 0 for no limit")
	flag.IntVar(&limits.MaxToolContext, "max-tool-context", limits.MaxToolContext,
		"bytes of tool history sent back to the model, for every provider")
	showVersion := flag.Bool("version", false, "print the version and stop")
	flag.Parse()
	if *showVersion {
		fmt.Println("aetherd", config.Version())
		return nil
	}
	// A budget given on the command line applies to every provider.
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "max-tool-context" {
			limits.ProviderToolContext = nil
		}
	})
	if *maxConcurrent < 1 || limits.MaxDuration <= 0 || limits.MaxToolContext <= 0 || limits.MaxTokens < 0 {
		return errors.New("-max-concurrent, -max-duration, and -max-tool-context must be positive, and -max-tokens not negative")
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// config.Load has checked that an address reachable from other computers
	// is served over HTTPS, by its public name.
	if err := os.MkdirAll(cfg.Home, 0o700); err != nil {
		return fmt.Errorf("create data directory: %w", err)
	}
	if err := os.Chmod(cfg.Home, 0o700); err != nil {
		return fmt.Errorf("protect data directory: %w", err)
	}
	if err := security.CheckPrivate(cfg.Home); err != nil {
		return err
	}
	if len(cfg.Socket()) > config.MaxSocketPath {
		return fmt.Errorf("AETHER_HOME is too long for a socket path (%s)", cfg.Socket())
	}
	// The lock must be held before recovery, which assumes that no other
	// daemon is running executions from this database.
	unlock, err := lock(cfg.LockFile())
	if err != nil {
		return err
	}
	defer unlock()

	token, err := security.LoadOrCreateToken(cfg.TokenFile())
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := sqlite.Open(ctx, cfg.Database())
	if err != nil {
		return err
	}
	defer store.Close()
	people, err := accounts.Open(ctx, cfg.Accounts())
	if err != nil {
		return err
	}
	defer people.Close()
	trail, err := audit.Open(ctx, cfg.Audit())
	if err != nil {
		return err
	}
	defer trail.Close()

	key := security.ProviderKey
	if os.Getenv("AETHER_TEST_MODELS") == "1" {
		// Under test, no request ever reaches a real model with the owner's
		// keys, whatever an agent names: the keys are not read at all.
		key = func(string, string) func(context.Context) (string, error) {
			return func(context.Context) (string, error) {
				return "", errors.New("real models are off while AETHER_TEST_MODELS=1")
			}
		}
	}
	keys := map[string]func(context.Context) (string, error){
		"groq":   key("GROQ_API_KEY", "aether-groq"),
		"gemini": key("GEMINI_API_KEY", "aether-gemini"),
	}
	providers := inference.Registry{
		"groq":   groq.New(keys["groq"]),
		"gemini": gemini.New(keys["gemini"]),
	}
	// A model on this Mac, if a server for one is running. Nothing needs it.
	var onThisMac func(context.Context) []api.Model
	if *localURL != "" {
		local := groq.NewCompatible("local", *localURL, func(context.Context) (string, error) { return "", nil })
		local.ReasoningEffort = localReasoning()
		providers["local"] = local
		onThisMac = localLister(*localURL)
	}
	models := modelLister(keys, os.Getenv("AETHER_TEST_MODELS") == "1", onThisMac)
	// A stand-in model that makes no network calls, for the automated tests
	// only.
	if os.Getenv("AETHER_TEST_MODELS") == "1" {
		providers["fake"] = fake.Provider{}
	}
	toolRuntime, err := tools.New(cfg.Home, store)
	if err != nil {
		return err
	}
	defer toolRuntime.Close()
	toolRuntime.Servers, toolRuntime.Secret = store, security.Keychain
	// The owner's folders to search, kept in step, and searched by meaning
	// where a folder has a model.
	searchIndex := search.NewIndex(store, embedWith(providers))
	searchIndex.KeepGraphsIn(cfg.Home, 0)
	toolRuntime.Index = searchIndex
	index := search.NewIndexer(store, log)
	index.Protected, index.Index = cfg.Home, searchIndex
	index.Extract = docs.New(cfg.Home).Text
	if os.Getenv("AETHER_TEST_MODELS") == "1" {
		toolRuntime.Mac = testMac
	}
	toolRuntime.Inbox = inbox()
	toolRuntime.Report = reportTo(trail, accounts.Owner, log)
	engine := execution.NewEngine(store, providers, toolRuntime, limits)
	engine.UseRules(&rules.Matcher{Store: store, Builtin: toolRuntime.Builtin})
	if err := engine.Recover(ctx); err != nil {
		return err
	}
	sched := scheduler.New(engine, store, *maxConcurrent, log)

	flows := workflow.NewRunner(store, engine, sched.Wake, log)
	sched.Finished = flows.Wake
	flows.Look = pageLooker(store, toolRuntime)
	flows.Stop = stopWork(sched)
	flows.Mail = mailReader(toolRuntime)

	listener, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	// The lock is held, so any socket left here belongs to a dead daemon.
	if err := os.Remove(cfg.Socket()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove old socket: %w", err)
	}
	socket, err := net.Listen("unix", cfg.Socket())
	if err != nil {
		return fmt.Errorf("listen on socket: %w", err)
	}
	if err := os.Chmod(cfg.Socket(), 0o600); err != nil {
		return fmt.Errorf("protect socket: %w", err)
	}
	sessions := ui.NewSessions()
	// Every other account has its own data and workers.
	others := &tenants{
		ctx: ctx, home: cfg.Home, people: people, providers: providers, limits: limits, most: *maxConcurrent, log: log,
		sessions: sessions, address: listener.Addr().String(), byName: map[string]*tenant{},
		publicURL: cfg.PublicURL, tls: cfg.TLSCert != "", trail: trail, models: models, expireAfter: *expireAfter,
	}
	defer others.close()
	handlers := &api.Server{
		Store: store, Engine: engine, Scheduler: sched,
		Providers: providers, Models: models, Tools: toolRuntime, Token: token, Log: log,
		// Event streams end when shutdown begins.
		Stop: ctx.Done(), Sessions: sessions, Accounts: people, Workflows: flows,
		Address: listener.Addr().String(), Tenants: others.get, AccountChanged: others.changed,
		PublicURL: cfg.PublicURL, TLS: cfg.TLSCert != "", Audit: trail, CaseStore: openCaseStore, Indexer: index,
		SearchIndex: searchIndex, Embedders: embedderCheck(providers), Version: config.Version(),
	}
	// The owner's phone, if a Telegram bot is set up.
	bridge := phone(ctx, store, engine, sched, flows, toolRuntime, trail, log)
	if bridge != nil {
		handlers.Phone = bridge
		toolRuntime.Phone = bridge.Notify
	}
	others.startAll(ctx)
	server, local := newServer(handlers.NetworkHandler()), newServer(handlers.Handler())

	schedulerDone := make(chan struct{})
	go func() {
		defer close(schedulerDone)
		sched.Run(ctx)
	}()
	flowsDone := make(chan struct{})
	go func() {
		defer close(flowsDone)
		flows.Run(ctx)
	}()
	indexDone := make(chan struct{})
	go func() {
		defer close(indexDone)
		index.Run(ctx)
	}()
	expireDone := make(chan struct{})
	go func() {
		defer close(expireDone)
		expireApprovals(ctx, engine, sched.Wake, trail, accounts.Owner, *expireAfter, log)
	}()
	phoneDone := make(chan struct{})
	go func() {
		defer close(phoneDone)
		if bridge != nil {
			bridge.Run(ctx)
		}
	}()
	attentionDone := make(chan struct{})
	go func() {
		defer close(attentionDone)
		if *notifyMe {
			attention.New(store, notify.Desktop, attentionEvery, log).Run(ctx)
		}
	}()
	serveErr := make(chan error, 2)
	go func() {
		if cfg.TLSCert != "" {
			server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
			serveErr <- server.ServeTLS(listener, cfg.TLSCert, cfg.TLSKey)
			return
		}
		serveErr <- server.Serve(listener)
	}()
	go func() { serveErr <- local.Serve(socket) }()
	log.Info("daemon listening", "addr", listener.Addr().String(), "home", cfg.Home, "public_url", cfg.PublicURL, "https", cfg.TLSCert != "")

	select {
	case err = <-serveErr:
		err = fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err = errors.Join(server.Shutdown(shutdownCtx), local.Shutdown(shutdownCtx)); err != nil {
			err = fmt.Errorf("shut down server: %w", err)
		}
	}
	stop()
	<-schedulerDone
	<-flowsDone
	<-attentionDone
	<-phoneDone
	<-expireDone
	<-indexDone
	return err
}

func newServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       time.Minute,
	}
}

// lock takes an exclusive lock that the kernel releases if the process dies.
func lock(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another daemon is using this data directory: %w", err)
	}
	return func() { f.Close() }, nil
}

// testMac stands in for the Mac's apps in the automated tests: it says what
// it would have run, and runs nothing, so that no test touches the user's
// Reminders, Calendar, Notes, or Mail.
func testMac(_ context.Context, program string, args ...string) (string, error) {
	given := args
	for i, a := range args {
		if a == "--" {
			given = args[i+1:]
			break
		}
	}
	return fmt.Sprintf("test: would run %s with %q", filepath.Base(program), given), nil
}

// pageLooker reads web pages for workflows' watches, as each step's agent may.
// Under test it reads nothing, and says what it would have read.
func pageLooker(store interface {
	GetAgent(ctx context.Context, id string) (agent.Agent, error)
}, runtime *tools.Runtime) func(ctx context.Context, agentID, url string) (string, error) {
	if os.Getenv("AETHER_TEST_MODELS") == "1" {
		return func(_ context.Context, _, url string) (string, error) { return "test: would read " + url, nil }
	}
	return func(ctx context.Context, agentID, url string) (string, error) {
		a, err := store.GetAgent(ctx, agentID)
		if err != nil {
			return "", err
		}
		return runtime.LookAt(ctx, a, url)
	}
}

// stopWork interrupts the work of an execution a workflow run was stopped with.
func stopWork(sched *scheduler.Scheduler) func(context.Context, string) {
	return func(ctx context.Context, executionID string) {
		// It is cancelled in the store already; this ends what is running.
		_, _ = sched.Cancel(ctx, executionID)
	}
}

// openCaseStore opens the database a replay runs in.
func openCaseStore(ctx context.Context, path string) (replay.Store, error) {
	return sqlite.Open(ctx, path)
}

// embedWith turns text into vectors with a model named provider:model, from
// a provider that can.
func embedWith(providers inference.Registry) search.Embed {
	return func(ctx context.Context, model string, texts []string, query bool) ([][]float32, error) {
		name, m, _ := strings.Cut(model, ":")
		p, err := providers.Get(name)
		if err != nil {
			return nil, err
		}
		e, ok := p.(inference.Embedder)
		if !ok {
			return nil, fmt.Errorf("%s cannot make vectors", name)
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return e.Embed(ctx, m, texts, query)
	}
}

// embedderCheck says whether a model can make vectors here: a model on this
// Mac (local:, through Ollama), Gemini (in the cloud), or, under test,
// fake:embed.
func embedderCheck(providers inference.Registry) func(model string) (bool, error) {
	return func(model string) (bool, error) {
		name, m, ok := strings.Cut(model, ":")
		if !ok || m == "" || len(model) > 200 {
			return false, errors.New("a model is provider:model, such as local:nomic-embed-text")
		}
		if _, err := providers.Get(name); err != nil {
			return false, fmt.Errorf("there is no %s provider here", name)
		}
		switch name {
		case "local", "fake":
			return false, nil
		case "gemini":
			return true, nil
		}
		return false, fmt.Errorf("%s models cannot make vectors; use local:MODEL (Ollama) or gemini:gemini-embedding-001", name)
	}
}

// localReasoning is how much a model on this Mac thinks before answering:
// "none" unless AETHER_LOCAL_REASONING says otherwise ("low", "medium",
// "high"), or "default", which sends nothing and leaves it to the model.
// Thinking models such as qwen3.5 otherwise spend seconds on every reply.
func localReasoning() string {
	switch v := os.Getenv("AETHER_LOCAL_REASONING"); v {
	case "":
		return "none"
	case "default":
		return ""
	default:
		return v
	}
}
