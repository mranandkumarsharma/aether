// Package api serves the local HTTP API. Each feature has its own handler type
// holding only what it needs; see docs/modules.md.
package api

import (
	"aether/internal/replay"
	"aether/internal/search"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"

	"aether/internal/accounts"
	"aether/internal/execution"
	"aether/internal/registry"
	"aether/internal/ui"
)

const (
	maxBodyBytes  = 1 << 20
	maxEventsPage = 500
	maxQueued     = 100
	recentLimit   = 50
	// maxListLimit is the most a list gives at once, however much is asked for.
	maxListLimit = 5000
)

// Store is everything the features need together. Each is handed only its own
// part of it.
type Store interface {
	registry.Store
	agentStore
	runStore
	workflowStore
	connectionStore
	maintenanceStore
	statsStore
	changeStore
	chatStore
}

// ToolRuntime is likewise the sum of what the features ask of tools.
type ToolRuntime interface {
	registry.Tools
	Observer
	ServerChecker
}

type Engine interface {
	Create(ctx context.Context, agentID, input string) (execution.Execution, error)
	CreateTool(ctx context.Context, agentID, tool, arguments string) (execution.Execution, error)
	Decide(ctx context.Context, approvalID string, approve bool) (execution.Approval, error)
	Reconcile(ctx context.Context, invocationID string, succeeded bool) (execution.ToolInvocation, error)
	Partial(executionID string) string
	StartChat(ctx context.Context, agentID, message string, settings execution.ChatSettings) (execution.Session, execution.Execution, error)
	Reply(ctx context.Context, sessionID, message string) (execution.Execution, error)
	CheckChatSettings(s execution.ChatSettings) error
}

type Scheduler interface {
	Wake()
	Cancel(ctx context.Context, executionID string) (execution.Execution, error)
}

type Server struct {
	Store     Store
	Engine    Engine
	Scheduler Scheduler
	Providers registry.Providers
	// Models lists the models the page may offer, each saying whether its
	// provider has a key.
	Models func(context.Context) []Model
	Tools  ToolRuntime
	Token  string
	Log    *slog.Logger
	// Stop, when closed, ends open event streams.
	Stop <-chan struct{}
	// Workflows is woken when a run can advance.
	Workflows interface{ Wake() }
	// Address is where the dashboard is served.
	Address string
	// Sessions enables the dashboard when set.
	Sessions *ui.Sessions
	// Accounts are the people who may sign in with a password.
	Accounts accountStore
	// Tenants, when set, gives the server that holds an account's own data.
	// This server holds the owner's.
	Tenants func(ctx context.Context, account string) (*Server, error)
	// AccountChanged, when set, hears of each account added, changed, or
	// removed, after its sessions end.
	AccountChanged func(name string)
	// Account names whose data this server holds, empty for the owner. It is
	// part of the address of its webhooks.
	Account string
	// PublicURL is the page's address for other computers (https, no path),
	// empty when it is used only on this Mac. TLS says Aether serves HTTPS
	// itself; otherwise a proxy on this Mac does, in front of Address.
	PublicURL string
	TLS       bool
	// Audit, when set, records what people and agents do. Every account's
	// server shares one.
	Audit Auditor
	// Indexer, when set, is woken when folders to search are added, and
	// SearchIndex searches them, by meaning too.
	Indexer     interface{ Wake() }
	SearchIndex *search.Index
	// Embedders, when set, says whether a model can make vectors here, and
	// whether it is in the cloud.
	Embedders func(model string) (cloud bool, err error)
	// CaseStore, when set, opens the database a replay runs in; without it
	// runs can become test cases but not be replayed.
	CaseStore replay.Opener
	// Version names the daemon's build.
	Version string
	// Phone, when set, is the owner's Telegram bot. Only the owner's server
	// has it.
	Phone Phone

	// The features are built once, so that every handler shares their state.
	build   sync.Once
	table   []route
	hook    http.HandlerFunc
	login   http.HandlerFunc
	muxOnce sync.Once
	mux     *muxes
}

func (s *Server) reply() replier { return replier{s.Log} }

// grantsOf returns what an account's agents may reach.
func (s *Server) grantsOf(ctx context.Context, user string) (accounts.Grants, error) {
	if s.Accounts == nil {
		return accounts.Grants{}, nil
	}
	u, err := s.Accounts.Get(ctx, user)
	return u.Grants, err
}

// holder is the account whose data this server holds, as its session would
// say: an admin or not.
func (s *Server) holder(ctx context.Context) (ui.Session, error) {
	name := s.accountName()
	if s.Accounts == nil || name == accounts.Owner {
		return ui.Session{User: name, Admin: true}, nil
	}
	u, err := s.Accounts.Get(ctx, name)
	if err != nil {
		return ui.Session{}, err
	}
	return ui.Session{User: u.Name, Admin: u.Admin()}, nil
}

// knownAccount says whether an account exists here and may sign in, so that
// it can answer a step.
func (s *Server) knownAccount(ctx context.Context, name string) error {
	if name == accounts.Owner {
		return nil
	}
	if s.Accounts == nil {
		return errors.New("no other accounts here")
	}
	u, err := s.Accounts.Get(ctx, name)
	if err == nil && u.Disabled {
		err = errors.New("the account is switched off")
	}
	return err
}
