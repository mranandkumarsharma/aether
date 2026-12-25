package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aether/internal/accounts"
)

// people is an account store in memory, with plain passwords, for tests.
type people struct {
	mu    sync.Mutex
	users map[string]accounts.User
	pass  map[string]string
	// Two-step sign-in, simply: the app's code is always 123456, and each
	// account has one recovery code, rec-<name>, good once.
	pending, recovery map[string]bool
}

func newPeople() *people {
	return &people{users: map[string]accounts.User{accounts.Owner: {Name: accounts.Owner, Role: accounts.RoleAdmin}}, pass: map[string]string{},
		pending: map[string]bool{}, recovery: map[string]bool{}}
}

func (p *people) List(context.Context) ([]accounts.User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []accounts.User
	for _, u := range p.users {
		out = append(out, u)
	}
	return out, nil
}
func (p *people) Get(_ context.Context, name string) (accounts.User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u, ok := p.users[name]
	if !ok {
		return u, accounts.ErrNotFound
	}
	u.HasPassword = p.pass[name] != ""
	return u, nil
}
func (p *people) Add(_ context.Context, name, password string, role accounts.Role) (accounts.User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := accounts.CheckPassword(password); err != nil {
		return accounts.User{}, err
	}
	if _, ok := p.users[name]; ok {
		return accounts.User{}, accounts.ErrExists
	}
	p.users[name], p.pass[name] = accounts.User{Name: name, Role: role}, password
	return p.users[name], nil
}
func (p *people) SetPassword(_ context.Context, name, password string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := accounts.CheckPassword(password); err != nil {
		return err
	}
	p.pass[name] = password
	return nil
}
func (p *people) SetRole(_ context.Context, name string, role accounts.Role) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[name]
	u.Role = role
	p.users[name] = u
	return nil
}
func (p *people) SetDisabled(_ context.Context, name string, disabled bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[name]
	u.Disabled = disabled
	p.users[name] = u
	return nil
}
func (p *people) Remove(_ context.Context, name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if name == accounts.Owner {
		return accounts.ErrInvalid
	}
	delete(p.users, name)
	return nil
}
func (p *people) SetGrants(_ context.Context, name string, g accounts.Grants) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := g.Check(); err != nil {
		return err
	}
	u, ok := p.users[name]
	if !ok {
		return accounts.ErrNotFound
	}
	u.Grants = g
	p.users[name] = u
	return nil
}
func (p *people) Verify(_ context.Context, name, password string) (accounts.User, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	u, ok := p.users[name]
	if !ok || p.pass[name] == "" || p.pass[name] != password || u.Disabled {
		return accounts.User{}, accounts.ErrBadLogin
	}
	return u, nil
}

// ownData gives every account other than the owner a server of its own, made
// the first time it is needed, as the daemon does.
func ownData(t *testing.T, owner *Server) {
	var mu sync.Mutex
	others := map[string]*Server{}
	owner.Tenants = func(ctx context.Context, name string) (*Server, error) {
		mu.Lock()
		defer mu.Unlock()
		if s, ok := others[name]; ok {
			return s, nil
		}
		if _, err := owner.Accounts.Get(ctx, name); err != nil {
			return nil, err
		}
		s := newServer(t)
		s.Accounts, s.Sessions, s.Account = owner.Accounts, owner.Sessions, name
		others[name] = s
		return s, nil
	}
}

// fromPage sends a request as the page would, with a session if given.
func fromPage(h http.Handler, method, path, session, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:7878"
	if session != "" {
		req.Header.Set("Authorization", "Aether-Session "+session)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestSigningInWithAPassword(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	s.Accounts = p
	ownData(t, s)
	h := s.Handler()
	ctx := context.Background()
	if _, err := p.Add(ctx, "ana", "ana's long password", accounts.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Add(ctx, "bo", "bo's long password", accounts.RoleMember); err != nil {
		t.Fatal(err)
	}

	// Right password: a session that knows who it is.
	signed := decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password"}`), http.StatusCreated)
	if signed.User != "ana" || !signed.Admin || signed.Session == "" {
		t.Fatalf("session = %+v", signed)
	}
	me := decodeAs[Me](t, fromPage(h, "GET", "/v1/me", signed.Session, ""), http.StatusOK)
	if me.Name != "ana" || !me.Admin || !me.HasPassword {
		t.Fatalf("me = %+v", me)
	}
	// Wrong password, unknown name: the same refusal.
	for _, body := range []string{`{"name":"ana","password":"wrong"}`, `{"name":"nobody","password":"ana's long password"}`} {
		if rec := fromPage(h, "POST", "/v1/login", "", body); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "wrong name or password") {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	// A member signs in too, as a member.
	bo := decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"bo","password":"bo's long password"}`), http.StatusCreated)
	if bo.Admin || bo.User != "bo" {
		t.Errorf("bo = %+v", bo)
	}
	// A page on another site cannot sign in.
	req := httptest.NewRequest("POST", "/v1/login", strings.NewReader(`{"name":"ana","password":"ana's long password"}`))
	req.Host, req.Header["Origin"] = "127.0.0.1:7878", []string{"http://evil.example"}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("signed in from another site: %d", rec.Code)
	}

	// Signing out ends the session.
	if rec := fromPage(h, "POST", "/v1/logout", signed.Session, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec := fromPage(h, "GET", "/v1/me", signed.Session, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("an ended session still works: %d", rec.Code)
	}
}

func TestGuessingPasswordsIsSlowedDown(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	s.Accounts = p
	ownData(t, s)
	h := s.Handler()
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleAdmin)
	for range freeTries {
		fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"guess"}`)
	}
	rec := fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password"}`)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("after %d guesses: %d %s", freeTries, rec.Code, rec.Body)
	}

	// The wait grows with each guess, up to a limit, and success clears it.
	l := newLoginLimits()
	now := time.Now()
	l.now = func() time.Time { return now }
	try := func() time.Duration { _, wait := l.take("k"); return wait }
	for range freeTries {
		if w := try(); w != 0 {
			t.Fatalf("a free try had to wait %s", w)
		}
	}
	first := try()
	now = now.Add(first)
	if w := try(); w != 0 {
		t.Fatalf("still waiting after the wait: %s", w)
	}
	if second := try(); first != firstWait || second != 2*firstWait {
		t.Errorf("waits %s then %s", first, second)
	}
	for range 20 {
		now = now.Add(try())
		try()
	}
	if w := try(); w != longestWait {
		t.Errorf("longest wait %s", w)
	}
	now = now.Add(longestWait + time.Second)
	if w := try(); w != 0 {
		t.Errorf("still waiting after the lock: %s", w)
	}
	// A try that was no wrong guess is taken back whole.
	before := l.fails["k"]
	now = now.Add(time.Second)
	one, _ := l.take("k")
	l.undo(one)
	if l.fails["k"] != before {
		t.Errorf("taken back: %+v, before %+v", l.fails["k"], before)
	}
	l.succeeded("k")
	if len(l.fails) != 0 {
		t.Error("success did not clear the count")
	}
}

func TestAdminsManageAccounts(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	s.Accounts = p
	ownData(t, s)
	h := s.Handler()
	// The token is the owner: it may manage accounts.
	made := decodeAs[accounts.User](t, call(h, "POST", "/v1/users", "secret", `{"name":"cy","password":"cy's long password","role":"admin"}`), http.StatusCreated)
	if made.Name != "cy" || !made.Admin() {
		t.Fatalf("made = %+v", made)
	}
	if rec := call(h, "POST", "/v1/users", "secret", `{"name":"cy","password":"another long one","role":"admin"}`); rec.Code != http.StatusConflict {
		t.Errorf("a second cy: %d", rec.Code)
	}
	if rec := call(h, "POST", "/v1/users", "secret", `{"name":"dee","password":"short"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a short password: %d", rec.Code)
	}
	cy := decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"cy","password":"cy's long password"}`), http.StatusCreated)

	// A session that is not an admin's may not manage accounts.
	code := decodeAs[UICode](t, call(h, "POST", "/v1/ui/codes", "secret", `{}`), http.StatusCreated)
	plain := decodeAs[UISession](t, fromPage(h, "POST", "/v1/ui/sessions", "", `{"code":"`+code.Code+`"}`), http.StatusCreated)
	if plain.User != accounts.Owner || plain.Admin {
		t.Fatalf("code session = %+v", plain)
	}
	if rec := fromPage(h, "GET", "/v1/users", plain.Session, ""); rec.Code != http.StatusForbidden {
		t.Errorf("a plain session listed accounts: %d", rec.Code)
	}
	list := decodeAs[UserList](t, fromPage(h, "GET", "/v1/users", cy.Session, ""), http.StatusOK)
	if len(list.Users) != 2 {
		t.Fatalf("users = %+v", list.Users)
	}

	// Disabling an account ends its sessions at once.
	call(h, "POST", "/v1/users", "secret", `{"name":"eve","password":"eve's long password","role":"admin"}`)
	eve := decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"eve","password":"eve's long password"}`), http.StatusCreated)
	changed := decodeAs[accounts.User](t, fromPage(h, "PATCH", "/v1/users/eve", cy.Session, `{"disabled":true}`), http.StatusOK)
	if !changed.Disabled {
		t.Fatalf("eve = %+v", changed)
	}
	if rec := fromPage(h, "GET", "/v1/me", eve.Session, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("a disabled account's session still works: %d", rec.Code)
	}
	if rec := fromPage(h, "POST", "/v1/login", "", `{"name":"eve","password":"eve's long password"}`); rec.Code != http.StatusUnauthorized {
		t.Errorf("a disabled account signed in: %d", rec.Code)
	}
	if rec := fromPage(h, "DELETE", "/v1/users/"+accounts.Owner, cy.Session, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("removed the owner: %d", rec.Code)
	}
	if rec := fromPage(h, "DELETE", "/v1/users/eve", cy.Session, ""); rec.Code != http.StatusNoContent {
		t.Errorf("remove eve: %d", rec.Code)
	}
	if rec := fromPage(h, "PATCH", "/v1/users/eve", cy.Session, `{"disabled":false}`); rec.Code != http.StatusNotFound {
		t.Errorf("changed a removed account: %d", rec.Code)
	}
}

func TestChangingYourOwnPassword(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	s.Accounts = p
	ownData(t, s)
	h := s.Handler()
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleAdmin)
	first := decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password"}`), http.StatusCreated)
	second := decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password"}`), http.StatusCreated)
	if rec := fromPage(h, "POST", "/v1/me/password", first.Session, `{"current":"wrong","new":"a brand new password"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("changed with a wrong current password: %d", rec.Code)
	}
	fresh := decodeAs[UISession](t, fromPage(h, "POST", "/v1/me/password", first.Session,
		`{"current":"ana's long password","new":"a brand new password"}`), http.StatusOK)
	// Every older session ends; the new one works.
	for _, old := range []string{first.Session, second.Session} {
		if rec := fromPage(h, "GET", "/v1/me", old, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("an old session still works: %d", rec.Code)
		}
	}
	if rec := fromPage(h, "GET", "/v1/me", fresh.Session, ""); rec.Code != http.StatusOK {
		t.Errorf("the new session does not work: %d", rec.Code)
	}
	// The owner, signed in from this Mac, sets a first password without one.
	code := decodeAs[UICode](t, call(h, "POST", "/v1/ui/codes", "secret", `{"admin":true}`), http.StatusCreated)
	owner := decodeAs[UISession](t, fromPage(h, "POST", "/v1/ui/sessions", "", `{"code":"`+code.Code+`"}`), http.StatusCreated)
	if rec := fromPage(h, "POST", "/v1/me/password", owner.Session, `{"new":"the owner's password"}`); rec.Code != http.StatusOK {
		t.Fatalf("the owner could not set a first password: %d %s", rec.Code, rec.Body)
	}
	if rec := fromPage(h, "POST", "/v1/login", "", `{"name":"owner","password":"the owner's password"}`); rec.Code != http.StatusCreated {
		t.Errorf("the owner could not sign in with it: %d", rec.Code)
	}
}

func (p *people) VerifyWithCode(ctx context.Context, name, password, code string) (accounts.User, error) {
	u, err := p.Verify(ctx, name, password)
	if err != nil || !u.TwoStep {
		return u, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case code == "":
		return accounts.User{}, accounts.ErrCodeNeeded
	case code == "123456":
		return u, nil
	case code == "rec-"+name && p.recovery[name]:
		p.recovery[name] = false
		return u, nil
	}
	return accounts.User{}, accounts.ErrBadCode
}

func (p *people) BeginTwoStep(_ context.Context, name string) (accounts.Setup, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending[name] = true
	return accounts.Setup{Secret: "SECRET", URI: "otpauth://totp/Aether:" + name + "?secret=SECRET"}, nil
}

func (p *people) EnableTwoStep(_ context.Context, name, code string) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.pending[name] || code != "123456" {
		return nil, accounts.ErrBadCode
	}
	u := p.users[name]
	u.TwoStep = true
	p.users[name], p.recovery[name], p.pending[name] = u, true, false
	return []string{"rec-" + name}, nil
}

func (p *people) DisableTwoStep(_ context.Context, name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.users[name]
	u.TwoStep = false
	p.users[name], p.recovery[name] = u, false
	return nil
}

func (p *people) RecoveryLeft(_ context.Context, name string) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.recovery[name] {
		return 1, nil
	}
	return 0, nil
}

func TestTwoStepSignIn(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	s.Accounts = p
	ownData(t, s)
	h := s.Handler()
	if _, err := p.Add(context.Background(), "ana", "ana's long password", accounts.RoleMember); err != nil {
		t.Fatal(err)
	}
	login := func(code string) *httptest.ResponseRecorder {
		return fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password","code":"`+code+`"}`)
	}
	signed := decodeAs[UISession](t, login(""), http.StatusCreated)

	setup := decodeAs[accounts.Setup](t, fromPage(h, "POST", "/v1/me/two-step", signed.Session, ""), http.StatusOK)
	if setup.Secret == "" || !strings.HasPrefix(setup.URI, "otpauth://") {
		t.Fatalf("setup = %+v", setup)
	}
	if rec := fromPage(h, "POST", "/v1/me/two-step/enable", signed.Session, `{"code":"999999"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a wrong code: %d", rec.Code)
	}
	codes := decodeAs[RecoveryCodes](t, fromPage(h, "POST", "/v1/me/two-step/enable", signed.Session, `{"code":"123456"}`), http.StatusOK)
	if len(codes.Codes) != 1 {
		t.Fatalf("codes = %+v", codes)
	}
	if me := decodeAs[Me](t, fromPage(h, "GET", "/v1/me", signed.Session, ""), http.StatusOK); !me.TwoStep || me.RecoveryLeft != 1 {
		t.Errorf("me = %+v", me)
	}

	// The password alone is not enough now; the page is told to ask for a code.
	if rec := login(""); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "code_required") {
		t.Errorf("no code: %d %s", rec.Code, rec.Body)
	}
	if rec := login("000000"); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "bad_code") {
		t.Errorf("wrong code: %d %s", rec.Code, rec.Body)
	}
	decodeAs[UISession](t, login("123456"), http.StatusCreated)
	decodeAs[UISession](t, login("rec-ana"), http.StatusCreated)
	if rec := login("rec-ana"); rec.Code != http.StatusUnauthorized {
		t.Errorf("a recovery code twice: %d", rec.Code)
	}

	// Turning it off needs the password again.
	if rec := fromPage(h, "POST", "/v1/me/two-step/disable", signed.Session, `{"password":"wrong one"}`); rec.Code != http.StatusForbidden {
		t.Errorf("disable with a wrong password: %d", rec.Code)
	}
	if rec := fromPage(h, "POST", "/v1/me/two-step/disable", signed.Session, `{"password":"ana's long password"}`); rec.Code != http.StatusNoContent {
		t.Errorf("disable: %d %s", rec.Code, rec.Body)
	}
	decodeAs[UISession](t, login(""), http.StatusCreated)
}

// Guesses sent all at once are counted as they come, not once they are checked.
func TestGuessesAtOnceAreSlowedDownToo(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleMember)
	slow := &slowPeople{people: p}
	s.Accounts = slow
	ownData(t, s)
	h := s.Handler()
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"a wrong password"}`)
		})
	}
	wg.Wait()
	if n := slow.checked.Load(); n > freeTries {
		t.Errorf("%d passwords were checked at once, at most %d may be", n, freeTries)
	}
}

// slowPeople take a while to check a password, as real hashing does.
type slowPeople struct {
	*people
	checked atomic.Int32
}

func (p *slowPeople) VerifyWithCode(ctx context.Context, name, password, code string) (accounts.User, error) {
	p.checked.Add(1)
	time.Sleep(50 * time.Millisecond)
	return p.people.VerifyWithCode(ctx, name, password, code)
}

// The right password with no code yet is not a wrong guess.
func TestAskingForTheCodeIsNotAGuess(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleMember)
	p.BeginTwoStep(context.Background(), "ana")
	if _, err := p.EnableTwoStep(context.Background(), "ana", "123456"); err != nil {
		t.Fatal(err)
	}
	s.Accounts = p
	ownData(t, s)
	h := s.Handler()
	for range freeTries + 2 {
		if rec := fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password"}`); !strings.Contains(rec.Body.String(), "code_required") {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
}

// A change that is refused changes nothing, and never leaves someone who lost
// a role signed in with it.
func TestARefusedChangeChangesNothing(t *testing.T) {
	s := newServer(t)
	p := newPeople()
	p.Add(context.Background(), "bea", "bea's long password", accounts.RoleAdmin)
	s.Accounts = p
	ownData(t, s)
	h := s.Handler()
	for _, body := range []string{
		`{"role":"member","password":"short"}`,
		`{"role":"member","two_step":true}`,
		`{"disabled":true,"role":"boss"}`,
	} {
		if rec := call(h, "PATCH", "/v1/users/bea", "secret", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", body, rec.Code)
		}
		if u, _ := p.Get(context.Background(), "bea"); u.Role != accounts.RoleAdmin || u.Disabled {
			t.Errorf("%s was refused, but changed the account: %+v", body, u)
		}
	}
}

// A session that may only run and approve cannot make itself more by setting
// the owner's first password and signing in with it.
func TestOnlyAnAdminSessionSetsTheOwnersFirstPassword(t *testing.T) {
	s := newServer(t)
	s.Accounts = newPeople()
	h := s.Handler()
	open := func(admin string) string {
		code := decodeAs[UICode](t, call(h, "POST", "/v1/ui/codes", "secret", `{"admin":`+admin+`}`), http.StatusCreated)
		return decodeAs[UISession](t, fromPage(h, "POST", "/v1/ui/sessions", "", `{"code":"`+code.Code+`"}`), http.StatusCreated).Session
	}
	const body = `{"new":"a long new password"}`
	if rec := fromPage(h, "POST", "/v1/me/password", open("false"), body); rec.Code != http.StatusForbidden {
		t.Errorf("an ordinary session set the owner's password: %d %s", rec.Code, rec.Body)
	}
	if rec := fromPage(h, "POST", "/v1/me/password", open("true"), body); rec.Code != http.StatusOK {
		t.Errorf("an admin session could not: %d %s", rec.Code, rec.Body)
	}
}
