package api

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aether/internal/accounts"
	"aether/internal/agent"
	"aether/internal/tools"
)

// twoAccounts is the owner's server with a member, ana, whose data is on a
// server of its own.
func twoAccounts(t *testing.T) (owner, ana *Server, h http.Handler, session string) {
	t.Helper()
	owner, ana = newServer(t), newServer(t)
	p := newPeople()
	p.Add(context.Background(), "ana", "ana's long password", accounts.RoleMember)
	owner.Accounts, ana.Accounts, ana.Sessions, ana.Account = p, p, owner.Sessions, "ana"
	// As the daemon does: ana's agents reach only what she was granted.
	ana.Tools.(*tools.Runtime).Ceiling = func(a agent.Agent) error {
		u, err := p.Get(context.Background(), "ana")
		if err != nil || u.Admin() {
			return err
		}
		return u.Grants.Allow(a)
	}
	owner.Tenants = func(_ context.Context, name string) (*Server, error) {
		if name == "ana" {
			return ana, nil
		}
		return nil, errors.New("no such account")
	}
	h = owner.Handler()
	signed := decodeAs[UISession](t, fromPage(h, "POST", "/v1/login", "", `{"name":"ana","password":"ana's long password"}`), http.StatusCreated)
	if signed.Admin || signed.User != "ana" {
		t.Fatalf("ana = %+v", signed)
	}
	return owner, ana, h, signed.Session
}

func TestEachAccountSeesOnlyItsOwnData(t *testing.T) {
	_, _, h, ana := twoAccounts(t)

	// The owner's agent, and ana's, each in its own data.
	call(h, "POST", "/v1/agents", "secret", `{"name":"helper","model":"fake:echo","instructions":"owner's"}`)
	mine := fromPage(h, "PUT", "/v1/agents", ana, `{"name":"helper","model":"fake:echo","instructions":"ana's","tools":["remember","recall"]}`)
	if mine.Code != http.StatusCreated {
		t.Fatalf("ana could not make an agent: %d %s", mine.Code, mine.Body)
	}
	ownerList := decodeAs[AgentList](t, call(h, "GET", "/v1/agents", "secret", ""), http.StatusOK)
	anaList := decodeAs[AgentList](t, fromPage(h, "GET", "/v1/agents", ana, ""), http.StatusOK)
	if len(ownerList.Agents) != 1 || ownerList.Agents[0].Instructions != "owner's" {
		t.Errorf("the owner sees %+v", ownerList.Agents)
	}
	if len(anaList.Agents) != 1 || anaList.Agents[0].Instructions != "ana's" {
		t.Errorf("ana sees %+v", anaList.Agents)
	}
	// Ana cannot reach the owner's agent by its id.
	if rec := fromPage(h, "GET", "/v1/agents/"+ownerList.Agents[0].ID, ana, ""); rec.Code != http.StatusNotFound {
		t.Errorf("ana read the owner's agent: %d", rec.Code)
	}
	// Her runs are hers.
	call(h, "POST", "/v1/agents/"+ownerList.Agents[0].ID+"/executions", "secret", `{"input":"owner's task"}`)
	fromPage(h, "POST", "/v1/agents/"+anaList.Agents[0].ID+"/executions", ana, `{"input":"ana's task"}`)
	runs := decodeAs[ExecutionList](t, fromPage(h, "GET", "/v1/executions", ana, ""), http.StatusOK)
	if len(runs.Executions) != 1 || runs.Executions[0].Input != "ana's task" {
		t.Errorf("ana's runs = %+v", runs.Executions)
	}
	// Each account's changes are its own.
	before := decodeAs[Changes](t, call(h, "GET", "/v1/changes", "secret", ""), http.StatusOK)
	fromPage(h, "PUT", "/v1/agents", ana, `{"name":"second","model":"fake:echo","instructions":"x"}`)
	after := decodeAs[Changes](t, call(h, "GET", "/v1/changes", "secret", ""), http.StatusOK)
	if before.Version != after.Version {
		t.Error("ana's change moved the owner's version")
	}
}

func TestAMemberReachesNothingOutsideAether(t *testing.T) {
	_, _, h, ana := twoAccounts(t)
	for why, body := range map[string]string{
		"a folder":     `{"name":"a","model":"fake:echo","instructions":"x","tools":["read_file"],"allowed_paths":["/tmp"]}`,
		"a command":    `{"name":"a","model":"fake:echo","instructions":"x","tools":["run_command"],"commands":[{"name":"ls","argv":["/bin/ls"]}]}`,
		"a web site":   `{"name":"a","model":"fake:echo","instructions":"x","tools":["web_fetch"],"allowed_hosts":["example.com"]}`,
		"an MCP tool":  `{"name":"a","model":"fake:echo","instructions":"x","mcp_tools":["files/read"]}`,
		"notify":       `{"name":"a","model":"fake:echo","instructions":"x","tools":["notify"]}`,
		"a skills dir": `{"name":"a","model":"fake:echo","instructions":"x","skills_dir":"/tmp"}`,
	} {
		if rec := fromPage(h, "PUT", "/v1/agents", ana, body); rec.Code != http.StatusForbidden && rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", why, rec.Code, rec.Body)
		}
	}
	steps := `"steps":[{"id":"a","type":"agent","agent":"helper","input":"{{input}}"}]`
	fromPage(h, "PUT", "/v1/agents", ana, `{"name":"helper","model":"fake:echo","instructions":"x"}`)
	if rec := fromPage(h, "PUT", "/v1/workflows", ana, `{"name":"w",`+steps+`,"triggers":[{"id":"f","type":"folder","folder":"/tmp"}]}`); rec.Code != http.StatusForbidden {
		t.Errorf("a folder trigger: %d %s", rec.Code, rec.Body)
	}
	if rec := fromPage(h, "PUT", "/v1/workflows", ana, `{"name":"w",`+steps+`,"triggers":[{"id":"m","type":"mail"}]}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "for admins") {
		t.Errorf("a mail trigger: %d %s", rec.Code, rec.Body)
	}
	// Routes for the whole Mac are not a member's.
	for _, c := range [][3]string{{"GET", "/v1/users", ""}, {"PUT", "/v1/mcp/servers", `{"name":"x","argv":["/bin/echo"]}`},
		{"GET", "/v1/mcp/servers", ""}, {"POST", "/v1/backups", `{"path":"/tmp/x.db"}`}} {
		if rec := fromPage(h, c[0], c[1], ana, c[2]); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d", c[0], c[1], rec.Code)
		}
	}
	// What is hers she may do: a workflow with a webhook, and her own account.
	if rec := fromPage(h, "PUT", "/v1/workflows", ana, `{"name":"w",`+steps+`,"triggers":[{"id":"hook1","type":"webhook","enabled":true}]}`); rec.Code != http.StatusOK {
		t.Fatalf("ana's workflow: %d %s", rec.Code, rec.Body)
	}
	if me := decodeAs[Me](t, fromPage(h, "GET", "/v1/me", ana, ""), http.StatusOK); me.Name != "ana" || me.Admin {
		t.Errorf("me = %+v", me)
	}
}

func TestWebhooksAreFoundByAccount(t *testing.T) {
	_, _, h, ana := twoAccounts(t)
	steps := `"steps":[{"id":"a","type":"agent","agent":"helper","input":"{{input}}"}]`
	fromPage(h, "PUT", "/v1/agents", ana, `{"name":"helper","model":"fake:echo","instructions":"x"}`)
	flow := decodeAs[Workflow](t, fromPage(h, "PUT", "/v1/workflows", ana,
		`{"name":"inbox",`+steps+`,"triggers":[{"id":"hook1","type":"webhook","enabled":true}]}`), http.StatusOK)
	made := decodeAs[HookSecret](t, fromPage(h, "POST", "/v1/workflows/"+flow.ID+"/hooks/hook1/secret", ana, ""), http.StatusCreated)
	if !strings.HasSuffix(made.URL, "/v1/hooks/ana/inbox/hook1") {
		t.Fatalf("url = %s", made.URL)
	}
	if rec := callHook(h, "/v1/hooks/ana/inbox/hook1", made.Secret, "hello", nil); rec.Code != http.StatusAccepted {
		t.Fatalf("ana's webhook: %d %s", rec.Code, rec.Body)
	}
	// Not the owner's address, and not an account that does not exist.
	if rec := callHook(h, "/v1/hooks/inbox/hook1", made.Secret, "hello", nil); rec.Code != http.StatusNotFound {
		t.Errorf("the owner's address found ana's webhook: %d", rec.Code)
	}
	if rec := callHook(h, "/v1/hooks/nobody/inbox/hook1", made.Secret, "hello", nil); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown account: %d", rec.Code)
	}
}

func TestGrantsLetAMemberReachWhatAnAdminAllows(t *testing.T) {
	_, ana, h, session := twoAccounts(t)
	base := t.TempDir()
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	docs, other := filepath.Join(base, "docs"), filepath.Join(base, "other")
	for _, d := range []string{docs, other} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	agentWith := func(paths string) string {
		return `{"name":"reader","model":"fake:echo","instructions":"x","tools":["read_file"],"allowed_paths":["` + paths + `"]}`
	}
	if rec := fromPage(h, "PUT", "/v1/agents", session, agentWith(docs)); rec.Code != http.StatusBadRequest {
		t.Fatalf("a folder before any grant: %d %s", rec.Code, rec.Body)
	}
	// Only an admin grants, and the grant names what it allows.
	if rec := fromPage(h, "PUT", "/v1/users/ana/grants", session, `{"read":["`+docs+`"]}`); rec.Code != http.StatusForbidden {
		t.Errorf("ana granted herself: %d", rec.Code)
	}
	granted := decodeAs[accounts.User](t, call(h, "PUT", "/v1/users/ana/grants", "secret",
		`{"read":["`+docs+`"],"hosts":["Example.com"],"commands":[{"name":"ls","argv":["/bin/ls"]}]}`), http.StatusOK)
	if len(granted.Grants.Read) != 1 || granted.Grants.Hosts[0] != "example.com" {
		t.Fatalf("grants = %+v", granted.Grants)
	}
	if me := decodeAs[Me](t, fromPage(h, "GET", "/v1/me", session, ""), http.StatusOK); len(me.Grants.Read) != 1 {
		t.Errorf("ana does not see her grants: %+v", me.Grants)
	}
	if rec := fromPage(h, "PUT", "/v1/agents", session, agentWith(docs)); rec.Code != http.StatusCreated {
		t.Fatalf("a granted folder: %d %s", rec.Code, rec.Body)
	}
	if rec := fromPage(h, "PUT", "/v1/agents", session, agentWith(other)); rec.Code != http.StatusBadRequest {
		t.Errorf("a folder not granted: %d", rec.Code)
	}
	if rec := fromPage(h, "PUT", "/v1/agents", session, `{"name":"web","model":"fake:echo","instructions":"x","tools":["web_fetch"],"allowed_hosts":["example.com"]}`); rec.Code != http.StatusCreated {
		t.Errorf("a granted site: %d %s", rec.Code, rec.Body)
	}
	steps := `"steps":[{"id":"a","type":"agent","agent":"reader","input":"{{input}}"}]`
	if rec := fromPage(h, "PUT", "/v1/workflows", session, `{"name":"w",`+steps+`,"triggers":[{"id":"f","type":"folder","folder":"`+docs+`"}]}`); rec.Code != http.StatusOK {
		t.Errorf("watching a granted folder: %d %s", rec.Code, rec.Body)
	}
	if rec := fromPage(h, "PUT", "/v1/workflows", session, `{"name":"w2",`+steps+`,"triggers":[{"id":"f","type":"folder","folder":"`+other+`"}]}`); rec.Code != http.StatusForbidden {
		t.Errorf("watching a folder not granted: %d", rec.Code)
	}

	// Taking the grant away stops the agent made before, at its next tool call.
	call(h, "PUT", "/v1/users/ana/grants", "secret", `{}`)
	list := decodeAs[AgentList](t, fromPage(h, "GET", "/v1/agents", session, ""), http.StatusOK)
	var reader agent.Agent
	for _, a := range list.Agents {
		if a.Name == "reader" {
			stored, err := ana.Store.GetAgent(context.Background(), a.ID)
			if err != nil {
				t.Fatal(err)
			}
			reader = stored
		}
	}
	if err := ana.Tools.(*tools.Runtime).Validate(reader, "read_file", `{"path":"docs/x"}`); err == nil || !strings.Contains(err.Error(), "not allowed now") {
		t.Fatalf("the agent still reads after the grant was taken away: %v", err)
	}
}
