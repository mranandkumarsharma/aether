package api

import (
	"context"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"aether/internal/accounts"
	"aether/internal/audit"
)

// audited is an owner's server whose accounts each have their own server, all
// sharing one audit log, as in the daemon.
func audited(t *testing.T) (http.Handler, *people) {
	t.Helper()
	trail, err := audit.Open(context.Background(), filepath.Join(t.TempDir(), "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { trail.Close() })
	owner := newServer(t)
	p := newPeople()
	owner.Accounts, owner.Audit = p, trail
	others := map[string]*Server{}
	owner.Tenants = func(ctx context.Context, name string) (*Server, error) {
		if s, ok := others[name]; ok {
			return s, nil
		}
		if _, err := p.Get(ctx, name); err != nil {
			return nil, err
		}
		s := newServer(t)
		s.Accounts, s.Sessions, s.Account, s.Audit = p, owner.Sessions, name, trail
		others[name] = s
		return s, nil
	}
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleAdmin)
	p.Add(context.Background(), "bo", "bo's long password", accounts.RoleMember)
	return owner.Handler(), p
}

func signIn(t *testing.T, h http.Handler, name, password string) string {
	t.Helper()
	return decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"`+name+`","password":"`+password+`"}`), http.StatusCreated).Session
}

func TestTheAuditLogRecordsWhoDidWhat(t *testing.T) {
	h, _ := audited(t)
	fromPage(h, "POST", "/v1/login", "", `{"name":"bo","password":"a guess"}`)
	ana := signIn(t, h, "ana", "ana's long password")
	fromPage(h, "PUT", "/v1/users/bo/grants", ana, `{"read":["/Users/bo/notes"],"hosts":["example.com"]}`)
	fromPage(h, "PATCH", "/v1/users/bo", ana, `{"role":"member"}`)
	bo := signIn(t, h, "bo", "bo's long password")

	all := decodeAs[AuditList](t, fromPage(h, "GET", "/v1/audit", ana, ""), http.StatusOK)
	find := func(list AuditList, action, account, actor string) *audit.Event {
		for i, e := range list.Events {
			if e.Action == action && e.Account == account && e.Actor == actor {
				return &list.Events[i]
			}
		}
		return nil
	}
	if e := find(all, audit.SignInFailed, "bo", ""); e == nil || e.From == "" {
		t.Errorf("no failed sign-in for bo with an address: %+v", all.Events)
	}
	if find(all, audit.SignedIn, "ana", "ana") == nil || find(all, audit.SignedIn, "bo", "bo") == nil {
		t.Error("sign-ins were not recorded")
	}
	if e := find(all, audit.GrantsChanged, "bo", "ana"); e == nil || !strings.Contains(e.Detail, "/Users/bo/notes") {
		t.Errorf("the grant change was not recorded: %+v", e)
	}
	if e := find(all, audit.AccountChanged, "bo", "ana"); e == nil || e.Detail != "role member" {
		t.Errorf("the account change was not recorded: %+v", e)
	}

	// A member reads only the entries about their own account, whatever they ask for.
	mine := decodeAs[AuditList](t, fromPage(h, "GET", "/v1/audit?account=ana", bo, ""), http.StatusOK)
	if len(mine.Events) == 0 {
		t.Fatal("bo sees nothing about his own account")
	}
	for _, e := range mine.Events {
		if e.Account != "bo" {
			t.Errorf("bo sees an entry about %s: %+v", e.Account, e)
		}
	}
	// The chain is checked by admins only.
	if rec := fromPage(h, "GET", "/v1/audit/verify", bo, ""); rec.Code != http.StatusForbidden {
		t.Errorf("a member checked the chain: %d", rec.Code)
	}
	if c := decodeAs[audit.Check](t, fromPage(h, "GET", "/v1/audit/verify", ana, ""), http.StatusOK); !c.Intact || c.Checked != 5 {
		t.Errorf("check = %+v", c)
	}
	// Pages run older and older.
	page := decodeAs[AuditList](t, fromPage(h, "GET", "/v1/audit?limit=2", ana, ""), http.StatusOK)
	next := decodeAs[AuditList](t, fromPage(h, "GET", "/v1/audit?limit=2&before="+strconv.FormatInt(page.Before, 10), ana, ""), http.StatusOK)
	if len(page.Events) != 2 || page.Before == 0 || next.Events[0].ID >= page.Events[1].ID {
		t.Errorf("paging: %+v then %+v", page, next)
	}
	if rec := fromPage(h, "GET", "/v1/audit?before=x", ana, ""); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad cursor: %d", rec.Code)
	}
}
