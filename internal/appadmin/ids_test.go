package appadmin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestAValidServiceIDIsAccepted(t *testing.T) {
	for _, good := range []string{"open-webui", "open_webui", "a", "a1-b_2", strings.Repeat("x", MaxServiceIDLength)} {
		if err := ValidateServiceID(good); err != nil {
			t.Errorf("the service id %q must be accepted: %v", good, err)
		}
	}
}

func TestAnInvalidServiceIDIsRefused(t *testing.T) {
	for _, bad := range []string{
		"OpenWebUI", "open webui", "open/webui", "open.webui", "open:webui",
		"café", "", " open-webui", "open-webui ", strings.Repeat("x", MaxServiceIDLength+1),
		"open\nwebui", "../etc/passwd", "%2e%2e",
	} {
		err := ValidateServiceID(bad)
		if err == nil {
			t.Errorf("the service id %q must be refused", bad)
			continue
		}
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("the error for %q is %v, want an invalid request error", bad, err)
		}
	}
}

func TestEveryCallThatNamesAServiceRefusesABadID(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "{}")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})
	ctx := context.Background()

	for _, bad := range []string{"OpenWebUI", strings.Repeat("x", MaxServiceIDLength+1), "", "open webui"} {
		if _, err := client.Get(ctx, bad); err == nil {
			t.Errorf("Get must refuse %q", bad)
		}
		if _, err := client.Status(ctx, bad); err == nil {
			t.Errorf("Status must refuse %q", bad)
		}
		if _, err := client.Stop(ctx, bad); err == nil {
			t.Errorf("Stop must refuse %q", bad)
		}
		if _, err := client.Start(ctx, bad); err == nil {
			t.Errorf("Start must refuse %q", bad)
		}
		if _, err := client.Remove(ctx, bad); err == nil {
			t.Errorf("Remove must refuse %q", bad)
		}
		if _, err := client.ConfirmRunning(ctx, bad); err == nil {
			t.Errorf("ConfirmRunning must refuse %q", bad)
		}
		if _, err := client.ConfirmAbsent(ctx, bad); err == nil {
			t.Errorf("ConfirmAbsent must refuse %q", bad)
		}
	}

	if len(ts.requests()) != 0 {
		t.Errorf("the device was asked %d times for a bad identifier, want none", len(ts.requests()))
	}
}

// ------------------------------------------------------------------ reserved

func TestTheCoreServicesAreReserved(t *testing.T) {
	reserved := []string{
		"pocket-console",
		"ainode-local-models",
		"ainode-pocket",
		"tiiny_model",
		"tiiny-model",
		"compose-manager",
		"ainode-job-0123456789ab",
	}
	for _, id := range reserved {
		if !IsReservedServiceID(id) {
			t.Errorf("the service id %q must be reserved", id)
		}
		if _, ok := ReservedReason(id); !ok {
			t.Errorf("the service id %q must carry a reason", id)
		}
	}
}

func TestAnOrdinaryServiceIsNotReserved(t *testing.T) {
	for _, id := range []string{"open-webui", "tailscale", "my-app", "ainode"} {
		if IsReservedServiceID(id) {
			t.Errorf("the service id %q must not be reserved", id)
		}
	}
}

func TestTheReservedListIsExactlyTheDocumentedSet(t *testing.T) {
	// The list is spelled out here rather than read from the package, so a
	// service that is added or dropped is a change in the test too.
	want := []string{
		"ainode-local-models",
		"ainode-pocket",
		"compose-manager",
		"pocket-comfyui",
		"pocket-console",
		"tiiny-model",
		"tiiny_model",
	}
	list := ReservedServices()
	got := make([]string, 0, len(list))
	for _, service := range list {
		got = append(got, service.ID)
	}
	if len(got) != len(want) {
		t.Fatalf("the reserved list holds %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("the reserved list holds %v, want %v", got, want)
		}
	}
	for _, service := range list {
		if service.Reason == "" {
			t.Errorf("the reserved service %q has no reason", service.ID)
		}
	}
}

func TestTheReservedListIsSortedAndCopied(t *testing.T) {
	list := ReservedServices()
	if len(list) == 0 {
		t.Fatal("the reserved list must not be empty")
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].ID > list[i].ID {
			t.Errorf("the reserved list is not sorted: %q before %q", list[i-1].ID, list[i].ID)
		}
	}
	list[0].ID = "changed"
	if ReservedServices()[0].ID == "changed" {
		t.Error("the reserved list must be a copy")
	}
}

func TestDestructiveCallsOnAReservedServiceAreRefusedBeforeTheDeviceIsAsked(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "{}")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})
	ctx := context.Background()

	for _, id := range []string{"pocket-console", "ainode-local-models", "ainode-pocket", "compose-manager"} {
		if _, err := client.Stop(ctx, id); err == nil {
			t.Errorf("Stop must refuse the reserved service %q", id)
		} else if !errors.Is(err, ErrProtected) {
			t.Errorf("the error for %q is %v, want a protected error", id, err)
		}
		if _, err := client.Remove(ctx, id); err == nil {
			t.Errorf("Remove must refuse the reserved service %q", id)
		} else if !errors.Is(err, ErrProtected) {
			t.Errorf("the error for %q is %v, want a protected error", id, err)
		}
	}

	if len(ts.requests()) != 0 {
		t.Errorf("the device was asked %d times to destroy a core service, want none", len(ts.requests()))
	}
}

func TestInstallingOverAReservedServiceIsRefused(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "{}")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.Install(context.Background(), InstallRequest{
		AppID:       "tailscale",
		ServiceID:   "ainode-pocket",
		Credentials: map[string]string{CredentialTailscaleAuthKey: "tskey-auth-0123456789"},
	})
	if err == nil {
		t.Fatal("installing over a core service must be refused")
	}
	if !errors.Is(err, ErrProtected) {
		t.Errorf("the error is %v, want a protected error", err)
	}
	if len(ts.requests()) != 0 {
		t.Error("the device must not be asked to overwrite a core service")
	}
}

func TestTheConsoleRefusesToDestroyItself(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, "{}")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})

	_, err := client.Remove(context.Background(), "pocket-console")
	if err == nil {
		t.Fatal("the console must not remove itself")
	}
	if !errors.Is(err, ErrProtected) {
		t.Errorf("the error is %v, want a protected error", err)
	}
	if !strings.Contains(err.Error(), "pocket-console") {
		t.Errorf("the error %q must name the service", err.Error())
	}
}

func TestAProtectedServiceCanStillBeReadAndStarted(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"status":"running","success":true}`)
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})
	ctx := context.Background()

	if _, err := client.Status(ctx, "pocket-console"); err != nil {
		t.Errorf("a protected service must still be readable: %v", err)
	}
	if _, err := client.Start(ctx, "pocket-console"); err != nil {
		t.Errorf("starting a protected service is not destructive: %v", err)
	}
}

func TestThePrivilegedOverrideIsNotAvailableYet(t *testing.T) {
	override, err := allowReservedOverride()
	if err == nil {
		t.Fatal("the privileged override must not be available yet")
	}
	if override.granted {
		t.Error("a refused override must grant nothing")
	}
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("the error is %v, want an invalid request error", err)
	}
}

func TestThePrivilegedOverrideLiftsTheProtectionWhenItExists(t *testing.T) {
	ts := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNoContent, "")
	})
	client := newTestClient(t, ts, Config{Key: "secret-key"})
	// The permission is internal on purpose, so the seam is exercised here
	// rather than through the public API.
	client.setReservedOverride(reservedOverride{granted: true})

	if _, err := client.Remove(context.Background(), "pocket-console"); err != nil {
		t.Fatalf("with the override in place the call must go through: %v", err)
	}
	if len(ts.requests()) != 1 {
		t.Errorf("the device saw %d requests, want 1", len(ts.requests()))
	}
}
