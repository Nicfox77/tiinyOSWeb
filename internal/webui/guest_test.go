package webui

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestGuestScope(t *testing.T) {
	r := httptest.NewRequest("POST", "/desktop/guest", nil)
	f := url.Values{"nonce": {strings.Repeat("f", 32)}, "action": {"open"}, "id": {"lab-test"}, "rows": {"30"}, "cols": {"80"}}
	r.PostForm = f
	a, ok := guestPayload(r, "first")
	if !ok {
		t.Fatal("guest rejected")
	}
	b, ok := guestPayload(r, "second")
	if !ok || a.Token == b.Token {
		t.Fatal("shared terminal")
	}
	f.Set("id", "rin")
	b, ok = guestPayload(r, "first")
	if !ok || a.Token == b.Token {
		t.Fatal("guest mismatch")
	}
	for k, v := range map[string]string{"id": "pocket-dev", "action": "exec", "cols": "9999", "nonce": "invalid"} {
		prev := f.Get(k)
		f.Set(k, v)
		if _, ok := guestPayload(r, "first"); ok {
			t.Fatal(k)
		}
		f.Set(k, prev)
	}
	f.Set("action", "upload")
	f.Set("path", "/root/example")
	f.Set("offset", "0")
	f.Set("size", "134217728")
	if _, ok := guestPayload(r, "first"); !ok {
		t.Fatal("correct size")
	}
	f.Set("size", "134217729")
	if _, ok := guestPayload(r, "first"); ok {
		t.Fatal("oversize")
	}
	if !validChange("create", "lab-test", "small-browser") || validChange("resize", "lab-test", "small-browser") || validChange("enable-browser", "pocket-dev", "") {
		t.Fatal("wrong access boundary")
	}
}
