package api

import (
	"net/http"
	"testing"
)

func TestMaintenanceRequests(t *testing.T) {
	h := newHandler(t)
	for name, c := range map[string][2]string{
		"relative path":       {"/v1/backups", `{"path":"copy.db"}`},
		"no age means no all": {"/v1/history/delete", `{}`},
		"negative age":        {"/v1/history/delete", `{"older_than_days":-1}`},
		"absurd age":          {"/v1/history/delete", `{"older_than_days":100000000}`},
	} {
		if rec := call(h, "POST", c[0], "secret", c[1]); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, rec.Code, rec.Body)
		}
	}
	session := signedIn(t, h)
	for _, path := range []string{"/v1/backups", "/v1/history/delete"} {
		if rec := browse(h, "POST", path, session, `{"older_than_days":0}`, nil); rec.Code != http.StatusForbidden {
			t.Errorf("%s from an ordinary browser session = %d", path, rec.Code)
		}
	}
}
