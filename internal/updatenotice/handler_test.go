package updatenotice

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonauth "github.com/gnacho/ocapps/internal/common/auth"
)

const adminRole = "71881883-1768-46bd-a24d-a356a2afdf7f"

func TestNotice(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _, _ := r.BasicAuth()
		role := "d7beeea8-8ff4-406b-8fb6-ab2dd81e6b11"
		switch user {
		case "admin":
			role = adminRole
		case "user":
		default:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("$expand") != "appRoleAssignments" {
			_, _ = fmt.Fprintf(w, `{"id":%q}`, user)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":%q,"appRoleAssignments":[{"appRoleId":%q}]}`, user, role)
	}))
	defer graph.Close()

	dir := t.TempDir()
	mux := http.NewServeMux()
	Register(mux, commonauth.NewGraphValidator(graph.URL, nil, nil), dir, "/a", "/b")

	get := func(path, user string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path+"/update-notice", nil)
		req.SetBasicAuth(user, "x")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	write := func(result string, at time.Time) {
		body := fmt.Sprintf(`{"id":"1","result":%q,"from":"0.1.9","to":"0.1.10","at":%q}`, result, at.UTC().Format(time.RFC3339))
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(name string, rec *httptest.ResponseRecorder, code int) {
		t.Helper()
		if rec.Code != code {
			t.Errorf("%s: got %d, want %d", name, rec.Code, code)
		}
	}

	expect("no notice", get("/a", "admin"), http.StatusNoContent)
	write("updated", time.Now())
	expect("bad credentials", get("/a", "nobody"), http.StatusUnauthorized)
	expect("a normal user sees nothing", get("/a", "user"), http.StatusNoContent)
	rec := get("/b", "admin")
	expect("an administrator sees it", rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), `"to":"0.1.10"`) {
		t.Errorf("body: %s", rec.Body)
	}
	write("updated", time.Now().Add(-15*24*time.Hour))
	expect("an old success is hidden", get("/a", "admin"), http.StatusNoContent)
	write("rolled_back", time.Now().Add(-60*24*time.Hour))
	expect("an old failure stays", get("/a", "admin"), http.StatusOK)
}
