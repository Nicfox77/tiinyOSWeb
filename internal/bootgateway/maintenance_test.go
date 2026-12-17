package bootgateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaintenanceSurvivesLockedStorageAndDeadConsole(t *testing.T) {
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "pocket.test:8090" || (r.Method == "POST" && r.Header.Get("Origin") != "http://pocket.test:8090") || r.Header.Get("X-Forwarded-For") != "" {
			t.Error("maintenance origin/host boundary changed")
		}
		w.WriteHeader(401)
		w.Write([]byte("independent maintenance login"))
	}))
	defer worker.Close()
	g, e := New(Config{Device: &fakeDevice{state: "locked"}, Backend: "http://127.0.0.1:1", MaintenanceBackend: worker.URL, AllowedHost: func(h string) bool { return h == "pocket.test:8090" }})
	if e != nil {
		t.Fatal(e)
	}
	for _, method := range []string{"GET", "POST"} {
		r := httptest.NewRequest(method, "http://pocket.test:8090/maintenance/", strings.NewReader(""))
		r.Header.Set("Origin", "http://pocket.test:8090")
		r.Header.Set("X-Forwarded-For", "untrusted")
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		if w.Code != 401 || !strings.Contains(w.Body.String(), "independent maintenance") {
			t.Fatal("recovery depended on storage or Docker", w.Code)
		}
	}
	r := httptest.NewRequest("POST", "http://pocket.test:8090/maintenance/action", nil)
	r.Header.Set("Origin", "http://evil.test")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("cross-origin recovery write proxied")
	}
	for _, bad := range []string{"http://remote.test:18498", "http://127.0.0.1:18498/path", "http://user@127.0.0.1:18498"} {
		if _, e := New(Config{Device: &fakeDevice{}, Backend: "http://127.0.0.1:1", MaintenanceBackend: bad, AllowedHost: func(string) bool { return true }}); e == nil {
			t.Fatal("remote/unexpected maintenance origin accepted")
		}
	}
}
