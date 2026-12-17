package devicectl

import (
	"context"
	"net/http"
	"testing"
)

func TestEmailBindingUsesExactDocumentedSequenceAndSingleSend(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]any{"code": 0}) })
	client := newTestClient(t, ts, nil)
	if e := client.EmailAction(context.Background(), "send", "test@example.invalid", "", "", ConfirmEmail("send")); e != nil {
		t.Fatal(e)
	}
	if e := client.EmailAction(context.Background(), "bind", "test@example.invalid", "123456", "", ConfirmEmail("bind")); e != nil {
		t.Fatal(e)
	}
	paths := []string{"/api/v1/account/check_mail_sign_up_status", "/api/v1/account/send_mail_code", "/api/v1/account/check_mail_code", "/api/v1/account/bind_email"}
	rows := ts.requests()
	if len(rows) != len(paths) {
		t.Fatal("unexpected requests", len(rows))
	}
	for i, p := range paths {
		if rows[i].Path != p || rows[i].Host != AccountVirtualHost {
			t.Fatal("wrong account route")
		}
	}
}
