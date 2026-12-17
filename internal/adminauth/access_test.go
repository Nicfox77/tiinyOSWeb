package adminauth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestPasswordChangePersistsAndRevokesEverySession(t *testing.T) {
	a := testAuth(t)
	first, _ := login(t, a)
	second, _ := login(t, a)
	r := httptest.NewRequest("POST", "http://console.test/administration/action", nil)
	r.AddCookie(first)
	if len(a.Sessions(r)) != 2 {
		t.Fatal("sessions not listed")
	}
	if a.ChangePassword(r, "wrong", "a-new-strong-test-password") == nil {
		t.Fatal("wrong current password accepted")
	}
	if e := a.ChangePassword(r, testPassword, "a-new-strong-test-password"); e != nil {
		t.Fatal(e)
	}
	for _, c := range []*http.Cookie{first, second} {
		q := httptest.NewRequest("GET", "http://console.test/", nil)
		q.AddCookie(c)
		if _, ok := a.lookup(q); ok {
			t.Fatal("old session survived password change")
		}
	}
	reloaded, e := New(a.path, []string{"http://console.test"})
	if e != nil {
		t.Fatal(e)
	}
	if verifyPassword(testPassword, reloaded.credential) || !verifyPassword("a-new-strong-test-password", reloaded.credential) {
		t.Fatal("password change not persistent")
	}
	raw, _ := os.ReadFile(a.path)
	if strings.Contains(string(raw), "a-new-strong-test-password") {
		t.Fatal("plaintext stored")
	}
	if st, _ := os.Stat(a.path); st.Mode().Perm() != 0600 {
		t.Fatal("password hash permissions")
	}
}
func TestSessionRevocationRetainsOnlyCurrentBrowser(t *testing.T) {
	a := testAuth(t)
	first, _ := login(t, a)
	second, _ := login(t, a)
	r := httptest.NewRequest("GET", "http://console.test/", nil)
	r.AddCookie(first)
	a.RevokeOthers(r)
	if len(a.Sessions(r)) != 1 {
		t.Fatal("other sessions retained")
	}
	q := httptest.NewRequest("GET", "http://console.test/", nil)
	q.AddCookie(second)
	if _, ok := a.lookup(q); ok {
		t.Fatal("revoked browser authenticated")
	}
	if _, ok := a.lookup(r); !ok {
		t.Fatal("current browser revoked")
	}
}
