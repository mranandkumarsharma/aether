package api

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"aether/internal/accounts"
	"aether/internal/audit"
	"aether/internal/ui"
)

// accountStore is what signing in and managing accounts need.
type accountStore interface {
	List(ctx context.Context) ([]accounts.User, error)
	Get(ctx context.Context, name string) (accounts.User, error)
	Add(ctx context.Context, name, password string, role accounts.Role) (accounts.User, error)
	SetPassword(ctx context.Context, name, password string) error
	SetRole(ctx context.Context, name string, role accounts.Role) error
	SetDisabled(ctx context.Context, name string, disabled bool) error
	Remove(ctx context.Context, name string) error
	Verify(ctx context.Context, name, password string) (accounts.User, error)
	VerifyWithCode(ctx context.Context, name, password, code string) (accounts.User, error)
	SetGrants(ctx context.Context, name string, g accounts.Grants) error
	BeginTwoStep(ctx context.Context, name string) (accounts.Setup, error)
	EnableTwoStep(ctx context.Context, name, code string) ([]string, error)
	DisableTwoStep(ctx context.Context, name string) error
	RecoveryLeft(ctx context.Context, name string) (int, error)
}

// Role is an account's role, admin or member.
type Role = accounts.Role

// LoginRequest signs in with a name and password, and for an account with
// two-step sign-in, a code from its app or a recovery code.
type LoginRequest struct {
	Name     string `json:"name"`
	Password string `json:"password"`
	Code     string `json:"code,omitempty"`
}

// TwoStepCode confirms or turns off two-step sign-in.
type TwoStepCode struct {
	Code     string `json:"code,omitempty"`
	Password string `json:"password,omitempty"`
}

// RecoveryCodes are shown once, when two-step sign-in is turned on.
type RecoveryCodes struct {
	Codes []string `json:"recovery_codes"`
}

// Me is who a session is for.
type Me struct {
	Name        string        `json:"name"`
	Role        accounts.Role `json:"role"`
	Admin       bool          `json:"admin"`
	HasPassword bool          `json:"has_password"`
	// TwoStep says sign-in needs a code too; RecoveryLeft is how many unused
	// recovery codes it has.
	TwoStep      bool `json:"two_step"`
	RecoveryLeft int  `json:"recovery_left,omitempty"`
	// Grants are what the account's agents may reach, when it is a member.
	Grants accounts.Grants `json:"grants"`
}

// Grants are what an admin lets an account's agents reach.
type Grants = accounts.Grants

// PasswordChange replaces the caller's password. Current may be empty only
// when there is no password yet.
type PasswordChange struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

// UserList is every account.
type UserList struct {
	Users []accounts.User `json:"users"`
}

// NewUser makes an account.
type NewUser struct {
	Name     string        `json:"name"`
	Password string        `json:"password"`
	Role     accounts.Role `json:"role"`
}

// UserChange changes an account; what is absent stays.
type UserChange struct {
	Role     *accounts.Role `json:"role,omitempty"`
	Disabled *bool          `json:"disabled,omitempty"`
	Password *string        `json:"password,omitempty"`
	// TwoStep false turns off someone's two-step sign-in, such as when they
	// lost their phone and codes. It cannot be turned on for them.
	TwoStep *bool `json:"two_step,omitempty"`
}

type userAPI struct {
	replier
	accounts accountStore
	sessions *ui.Sessions
	limits   *loginLimits
	// changed, when set, hears of each account added, changed, or removed.
	changed func(name string)
	// fromPage and client are the server's checks of where a request came from.
	fromPage func(*http.Request) bool
	client   func(*http.Request) string
	// note records in the audit log.
	note func(*http.Request, audit.Event)
}

func (h *userAPI) announce(name string) {
	if h.changed != nil {
		h.changed(name)
	}
}

func (h *userAPI) routes() []route {
	return []route{
		{"POST /v1/logout", h.logout, true},
		{"GET /v1/me", h.me, true},
		{"POST /v1/me/password", h.changePassword, true},
		{"POST /v1/me/two-step", h.beginTwoStep, true},
		{"POST /v1/me/two-step/enable", h.enableTwoStep, true},
		{"POST /v1/me/two-step/disable", h.disableTwoStep, true},
		{"GET /v1/users", h.list, false},
		{"POST /v1/users", h.add, false},
		{"PATCH /v1/users/{name}", h.change, false},
		{"DELETE /v1/users/{name}", h.remove, false},
		{"PUT /v1/users/{name}/grants", h.setGrants, false},
	}
}

// login needs no session: the password is the credential.
func (h *userAPI) login(w http.ResponseWriter, r *http.Request) {
	if !h.fromPage(r) {
		h.fail(w, http.StatusForbidden, "forbidden", "not a dashboard request")
		return
	}
	var req LoginRequest
	if !h.decode(w, r, &req) {
		return
	}
	tried := strings.ToLower(req.Name)
	keys := []string{"name:" + tried, "from:" + h.client(r)}
	attempt, wait := h.limits.take(keys...)
	if wait > 0 {
		h.note(r, audit.Event{Account: tried, Action: audit.SignInLimited, Detail: "refused without checking: too many wrong passwords"})
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		h.fail(w, http.StatusTooManyRequests, "too_many_attempts", "too many wrong passwords; try again in "+wait.Round(time.Second).String())
		return
	}
	u, err := h.accounts.VerifyWithCode(r.Context(), req.Name, req.Password, req.Code)
	if errors.Is(err, accounts.ErrBadLogin) {
		h.note(r, audit.Event{Account: tried, Action: audit.SignInFailed, Detail: "wrong name or password"})
		h.fail(w, http.StatusUnauthorized, "unauthorized", err.Error())
		return
	}
	// The password was right; the page asks for the code.
	if errors.Is(err, accounts.ErrCodeNeeded) {
		h.limits.undo(attempt)
		h.fail(w, http.StatusUnauthorized, "code_required", err.Error())
		return
	}
	if errors.Is(err, accounts.ErrBadCode) {
		h.note(r, audit.Event{Account: tried, Action: audit.SignInFailed, Detail: "wrong two-step code"})
		h.fail(w, http.StatusUnauthorized, "bad_code", "wrong code, or one used already")
		return
	}
	if err != nil {
		h.limits.undo(attempt)
		h.error(w, err)
		return
	}
	h.limits.succeeded(keys...)
	h.note(r, audit.Event{Account: u.Name, Actor: u.Name, Action: audit.SignedIn, Detail: "with a password"})
	session := h.sessions.Start(u.Name, u.Admin())
	h.respond(w, http.StatusCreated, UISession{Session: session, Admin: u.Admin(), User: u.Name})
}

func sessionOf(r *http.Request) string {
	session, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Aether-Session ")
	return session
}

func (h *userAPI) logout(w http.ResponseWriter, r *http.Request) {
	if session := sessionOf(r); session != "" {
		h.sessions.End(session)
	}
	if who := callerOf(r); who.User != "" {
		h.note(r, audit.Event{Account: who.User, Actor: who.User, Action: audit.SignedOut})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *userAPI) me(w http.ResponseWriter, r *http.Request) {
	who := callerOf(r)
	u, err := h.accounts.Get(r.Context(), who.User)
	if err != nil {
		h.error(w, err)
		return
	}
	me := Me{Name: u.Name, Role: u.Role, Admin: who.Admin, HasPassword: u.HasPassword, TwoStep: u.TwoStep, Grants: u.Grants}
	if u.TwoStep {
		if me.RecoveryLeft, err = h.accounts.RecoveryLeft(r.Context(), u.Name); err != nil {
			h.error(w, err)
			return
		}
	}
	h.respond(w, http.StatusOK, me)
}

// beginTwoStep makes a secret for the caller's authenticator app. Nothing
// changes until a code from it is given to enableTwoStep.
func (h *userAPI) beginTwoStep(w http.ResponseWriter, r *http.Request) {
	who := callerOf(r)
	u, err := h.accounts.Get(r.Context(), who.User)
	if err != nil {
		h.error(w, err)
		return
	}
	if !u.HasPassword {
		h.fail(w, http.StatusBadRequest, "invalid_request", "set a password first: two-step sign-in is a second step after it")
		return
	}
	setup, err := h.accounts.BeginTwoStep(r.Context(), u.Name)
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, setup)
}

func (h *userAPI) enableTwoStep(w http.ResponseWriter, r *http.Request) {
	var req TwoStepCode
	if !h.decode(w, r, &req) {
		return
	}
	who := callerOf(r)
	codes, err := h.accounts.EnableTwoStep(r.Context(), who.User, req.Code)
	if errors.Is(err, accounts.ErrBadCode) {
		h.fail(w, http.StatusBadRequest, "bad_code", "that code is not the one the app shows now; check the phone's clock")
		return
	}
	if err != nil {
		h.error(w, err)
		return
	}
	h.note(r, audit.Event{Account: who.User, Actor: who.User, Action: audit.AccountChanged, Detail: "two-step sign-in turned on"})
	h.respond(w, http.StatusOK, RecoveryCodes{Codes: codes})
}

// disableTwoStep needs the password again, so that a session left open is
// not enough to take the second step away.
func (h *userAPI) disableTwoStep(w http.ResponseWriter, r *http.Request) {
	var req TwoStepCode
	if !h.decode(w, r, &req) {
		return
	}
	who := callerOf(r)
	attempt, wait := h.limits.take("name:"+who.User, "from:"+h.client(r))
	if wait > 0 {
		h.fail(w, http.StatusTooManyRequests, "too_many_attempts", "too many wrong passwords; try again later")
		return
	}
	if _, err := h.accounts.Verify(r.Context(), who.User, req.Password); err != nil {
		h.fail(w, http.StatusForbidden, "forbidden", "the password is wrong")
		return
	}
	h.limits.undo(attempt)
	if err := h.accounts.DisableTwoStep(r.Context(), who.User); err != nil {
		h.error(w, err)
		return
	}
	h.note(r, audit.Event{Account: who.User, Actor: who.User, Action: audit.AccountChanged, Detail: "two-step sign-in turned off"})
	w.WriteHeader(http.StatusNoContent)
}

func (h *userAPI) changePassword(w http.ResponseWriter, r *http.Request) {
	var req PasswordChange
	if !h.decode(w, r, &req) {
		return
	}
	who := callerOf(r)
	u, err := h.accounts.Get(r.Context(), who.User)
	if err != nil {
		h.error(w, err)
		return
	}
	// Signing in with the password gives all an admin may do, so a session
	// that may only run and approve cannot set the first one.
	if !u.HasPassword && u.Admin() && !who.Admin {
		h.fail(w, http.StatusForbidden, "forbidden", "open the page with aether ui -admin to set the first password")
		return
	}
	if u.HasPassword {
		attempt, wait := h.limits.take("name:"+u.Name, "from:"+h.client(r))
		if wait > 0 {
			h.fail(w, http.StatusTooManyRequests, "too_many_attempts", "too many wrong passwords; try again later")
			return
		}
		if _, err := h.accounts.Verify(r.Context(), u.Name, req.Current); err != nil {
			h.note(r, audit.Event{Account: u.Name, Actor: u.Name, Action: audit.SignInFailed, Detail: "wrong current password when changing it"})
			h.fail(w, http.StatusForbidden, "forbidden", "the current password is wrong")
			return
		}
		h.limits.undo(attempt)
	}
	if err := h.accounts.SetPassword(r.Context(), u.Name, req.New); err != nil {
		h.error(w, err)
		return
	}
	h.note(r, audit.Event{Account: u.Name, Actor: who.User, Action: audit.PasswordChanged})
	// Every other session of the account ends; this browser gets a new one.
	h.sessions.EndFor(u.Name)
	h.respond(w, http.StatusOK, UISession{Session: h.sessions.Start(u.Name, who.Admin), Admin: who.Admin, User: u.Name})
}

func (h *userAPI) list(w http.ResponseWriter, r *http.Request) {
	all, err := h.accounts.List(r.Context())
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, UserList{Users: all})
}

func (h *userAPI) add(w http.ResponseWriter, r *http.Request) {
	var req NewUser
	if !h.decode(w, r, &req) {
		return
	}
	if req.Role == "" {
		req.Role = accounts.RoleMember
	}
	u, err := h.accounts.Add(r.Context(), req.Name, req.Password, req.Role)
	if err != nil {
		h.error(w, err)
		return
	}
	h.announce(u.Name)
	h.note(r, audit.Event{Account: u.Name, Actor: callerOf(r).User, Action: audit.AccountAdded, Detail: "role " + string(u.Role)})
	h.respond(w, http.StatusCreated, u)
}

func (h *userAPI) change(w http.ResponseWriter, r *http.Request) {
	var req UserChange
	if !h.decode(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	ctx := r.Context()
	if _, err := h.accounts.Get(ctx, name); err != nil {
		h.error(w, err)
		return
	}
	// All of it is checked before any of it is done.
	if req.TwoStep != nil && *req.TwoStep {
		h.fail(w, http.StatusBadRequest, "invalid_request", "only its owner can turn two-step sign-in on, with their app")
		return
	}
	if err := accounts.CheckChange(name, accounts.Change{Role: req.Role, Disabled: req.Disabled, Password: req.Password}); err != nil {
		h.error(w, err)
		return
	}
	var err error
	if req.Role != nil {
		err = h.accounts.SetRole(ctx, name, *req.Role)
	}
	if err == nil && req.Disabled != nil {
		err = h.accounts.SetDisabled(ctx, name, *req.Disabled)
	}
	if err == nil && req.Password != nil {
		err = h.accounts.SetPassword(ctx, name, *req.Password)
	}
	if err == nil && req.TwoStep != nil {
		err = h.accounts.DisableTwoStep(ctx, name)
	}
	// What a session may do was settled when it began: end them all, even if
	// only part of the change was made.
	h.sessions.EndFor(name)
	h.announce(name)
	if err != nil {
		h.error(w, err)
		return
	}
	var what []string
	if req.Role != nil {
		what = append(what, "role "+string(*req.Role))
	}
	if req.Disabled != nil {
		what = append(what, map[bool]string{true: "disabled", false: "enabled"}[*req.Disabled])
	}
	if req.Password != nil {
		what = append(what, "password reset")
	}
	if req.TwoStep != nil {
		what = append(what, "two-step sign-in turned off")
	}
	h.note(r, audit.Event{Account: name, Actor: callerOf(r).User, Action: audit.AccountChanged, Detail: strings.Join(what, "; ")})
	u, err := h.accounts.Get(ctx, name)
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, u)
}

// setGrants replaces what an account's agents may reach. It takes effect at
// once, for agents made before too: each tool call is checked against it.
func (h *userAPI) setGrants(w http.ResponseWriter, r *http.Request) {
	var g accounts.Grants
	if !h.decode(w, r, &g) {
		return
	}
	for _, list := range [][]string{g.Read, g.Write} {
		for i := range list {
			list[i] = filepath.Clean(expandHome(list[i]))
		}
	}
	for i := range g.Hosts {
		g.Hosts[i] = strings.ToLower(strings.TrimSpace(g.Hosts[i]))
	}
	for i := range g.Commands {
		expandProgram(g.Commands[i].Argv)
	}
	name := r.PathValue("name")
	if err := h.accounts.SetGrants(r.Context(), name, g); err != nil {
		h.error(w, err)
		return
	}
	h.announce(name)
	h.note(r, audit.Event{Account: name, Actor: callerOf(r).User, Action: audit.GrantsChanged, Detail: grantSummary(g)})
	u, err := h.accounts.Get(r.Context(), name)
	if err != nil {
		h.error(w, err)
		return
	}
	h.respond(w, http.StatusOK, u)
}

func (h *userAPI) remove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := h.accounts.Remove(r.Context(), name); err != nil {
		h.error(w, err)
		return
	}
	h.sessions.EndFor(name)
	h.announce(name)
	h.note(r, audit.Event{Account: name, Actor: callerOf(r).User, Action: audit.AccountRemoved})
	w.WriteHeader(http.StatusNoContent)
}

// loginLimits slows down guessing: after a few wrong passwords for a name, or
// from one address, each further try waits longer, up to a quarter of an hour.
type loginLimits struct {
	mu    sync.Mutex
	fails map[string]loginFailures
	now   func() time.Time
}

type loginFailures struct {
	count int
	last  time.Time
}

const (
	freeTries   = 5
	firstWait   = 30 * time.Second
	longestWait = 15 * time.Minute
	maxTracked  = 10000
)

func newLoginLimits() *loginLimits {
	return &loginLimits{fails: map[string]loginFailures{}, now: time.Now}
}

// attempt is one try, counted as wrong until it is known not to be.
type attempt struct {
	at     time.Time
	before map[string]loginFailures
}

// take counts a try against each key, or says how long to wait first. It is
// counted before the password is checked, which takes a while, so that many
// tries sent at once do not all get through.
func (l *loginLimits) take(keys ...string) (attempt, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var longest time.Duration
	for _, k := range keys {
		f := l.fails[k]
		if f.count < freeTries {
			continue
		}
		lock := firstWait << min(f.count-freeTries, 10)
		lock = min(lock, longestWait)
		if left := f.last.Add(lock).Sub(now); left > longest {
			longest = left
		}
	}
	if longest > 0 {
		return attempt{}, longest
	}
	if len(l.fails) >= maxTracked {
		for k, f := range l.fails {
			if now.Sub(f.last) > longestWait {
				delete(l.fails, k)
			}
		}
	}
	try := attempt{at: now, before: map[string]loginFailures{}}
	for _, k := range keys {
		f := l.fails[k]
		// A quiet quarter of an hour starts the count again.
		if now.Sub(f.last) > longestWait {
			f.count = 0
		}
		try.before[k] = f
		l.fails[k] = loginFailures{count: f.count + 1, last: now}
	}
	return try, 0
}

// undo takes back a try that was not a wrong guess.
func (l *loginLimits) undo(try attempt) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, before := range try.before {
		f, ok := l.fails[k]
		if !ok {
			continue
		}
		if f.count--; f.count <= 0 {
			delete(l.fails, k)
			continue
		}
		if f.last.Equal(try.at) {
			f.last = before.last
		}
		l.fails[k] = f
	}
}

func (l *loginLimits) succeeded(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.fails, k)
	}
}
