package appadmin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestTheClientRefusesAnAddressItCannotUse(t *testing.T) {
	for _, base := range []string{"ftp://127.0.0.1", "not a url at all", "http://"} {
		if _, err := New(Config{BaseURL: base}); err == nil {
			t.Errorf("the base URL %q must be refused", base)
		}
	}
}

func TestTheClientDefaultsAreApplied(t *testing.T) {
	client, err := New(Config{})
	if err != nil {
		t.Fatalf("building the client: %v", err)
	}
	if client.timeout != DefaultTimeout {
		t.Errorf("the read budget is %v, want %v", client.timeout, DefaultTimeout)
	}
	if client.mutationTimeout != DefaultMutationTimeout {
		t.Errorf("the mutation budget is %v, want %v", client.mutationTimeout, DefaultMutationTimeout)
	}
	if client.startTimeout != DefaultStartTimeout {
		t.Errorf("the start budget is %v, want %v", client.startTimeout, DefaultStartTimeout)
	}
	if client.maxBody != DefaultMaxBodyBytes {
		t.Errorf("the body cap is %d, want %d", client.maxBody, DefaultMaxBodyBytes)
	}
	if client.pollInterval != DefaultPollInterval {
		t.Errorf("the poll interval is %v, want %v", client.pollInterval, DefaultPollInterval)
	}
}

func TestTheInstallRequestCarriesNoComposeDocument(t *testing.T) {
	// The device installs a service from a compose file, and a browser could
	// hand one over. The request type must not have a field for one, or the
	// curated catalog would be a convention rather than a boundary.
	typ := reflect.TypeOf(InstallRequest{})
	for i := 0; i < typ.NumField(); i++ {
		name := strings.ToLower(typ.Field(i).Name)
		if strings.Contains(name, "compose") || strings.Contains(name, "yaml") {
			t.Errorf("the install request must not carry a compose document: %s", typ.Field(i).Name)
		}
	}
}

func TestTheInstallRequestSendsNoEnvFile(t *testing.T) {
	// The device's answer can carry an env_file field, but no recorded
	// install uses one, so this client does not send one.
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"id":"tailscale","status":"stopped"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "tailscale",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
	})
	if err != nil {
		t.Fatalf("installing: %v", err)
	}

	var body map[string]any
	if err := json.Unmarshal([]byte(ts.last(t).Body), &body); err != nil {
		t.Fatalf("the request body is not JSON: %v", err)
	}
	if _, ok := body["env_file"]; ok {
		t.Error("the install must not send an env file")
	}
	want := map[string]bool{"id": true, "name": true, "description": true, "compose_file": true}
	for key := range body {
		if !want[key] {
			t.Errorf("the install sends an unexpected key %q", key)
		}
	}
}

func TestACodeInAMutatingAnswerIsAnError(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"code":422,"message":"the compose file is invalid"}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "tailscale",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
	})
	if err == nil {
		t.Fatal("a refusal in the body must be reported")
	}
	if !errors.Is(err, ErrAPI) {
		t.Errorf("the error is %v, want an api error", err)
	}
}

func TestTheRedactHelperTakesASecretOutOfText(t *testing.T) {
	text := "the request with key secret-key was refused"
	got := Redact("secret-key", text)
	if strings.Contains(got, "secret-key") {
		t.Errorf("the text %q still carries the secret", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Errorf("the text %q does not show the secret as redacted", got)
	}
	if Redact("", text) != text {
		t.Error("an empty secret must leave the text alone")
	}
}

func TestTheCatalogIsACopy(t *testing.T) {
	first := Catalog()
	if len(first) == 0 {
		t.Fatal("the catalog must not be empty")
	}
	first[0].Name = "changed"
	if Catalog()[0].Name == "changed" {
		t.Error("the catalog must be a copy")
	}
}

func TestTheOutcomesAreNamed(t *testing.T) {
	if OutcomeNone.String() != "none" {
		t.Errorf("the zero outcome is %q, want none", OutcomeNone.String())
	}
	if OutcomeConfirmed.String() != "confirmed" {
		t.Errorf("the confirmed outcome is %q, want confirmed", OutcomeConfirmed.String())
	}
	if OutcomeAmbiguous.String() != "ambiguous" {
		t.Errorf("the ambiguous outcome is %q, want ambiguous", OutcomeAmbiguous.String())
	}
}

func TestTheErrorKindsAreNamed(t *testing.T) {
	for kind, want := range map[Kind]string{
		KindHTTP:        "http",
		KindAPI:         "api",
		KindNotFound:    "not found",
		KindConflict:    "conflict",
		KindTimeout:     "timeout",
		KindCanceled:    "canceled",
		KindUnreachable: "unreachable",
		KindDecode:      "decode",
		KindTooLarge:    "too large",
		KindInvalid:     "invalid",
		KindProtected:   "protected",
	} {
		if got := kind.String(); got != want {
			t.Errorf("the kind is %q, want %q", got, want)
		}
	}
}

func TestAnAnswerOfTheWrongShapeIsRefusedRatherThanReadAsEmpty(t *testing.T) {
	// An object that is not one of the shapes an endpoint uses is a wrong
	// answer. Reading it as an empty list would hide it.
	for _, path := range []string{"/api/services", "/api/services/resource-usage"} {
		ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, `{"detail":"not a list"}`)
		})
		client := newTestClient(t, ts, Config{Key: "secret-key"})

		var err error
		if path == "/api/services" {
			_, err = client.List(context.Background())
		} else {
			_, err = client.ResourceUsage(context.Background())
		}
		if err == nil {
			t.Errorf("the answer for %s must be refused", path)
			continue
		}
		if !errors.Is(err, ErrDecode) {
			t.Errorf("the error for %s is %v, want a decode error", path, err)
		}
	}
}
