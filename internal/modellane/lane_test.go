package modellane

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestKernelLockInteroperatesWithPythonAndPendingIntentPersists(t *testing.T) {
	root := t.TempDir()
	os.Chmod(root, 0700)
	Save(filepath.Join(root, "installation.json"), map[string]any{"protocol": 1, "gateway_shared": true, "host_forwarded": true})
	lane, e := New(root)
	if e != nil {
		t.Fatal(e)
	}
	release, e := lane.Acquire(context.Background(), "")
	if e != nil {
		t.Fatal(e)
	}
	script := "import fcntl,sys;f=open(sys.argv[1],'r+');\ntry: fcntl.flock(f,fcntl.LOCK_EX|fcntl.LOCK_NB)\nexcept BlockingIOError: print('excluded')"
	out, e := exec.Command("python3", "-c", script, filepath.Join(root, "device.lock")).CombinedOutput()
	if e != nil || strings.TrimSpace(string(out)) != "excluded" {
		t.Fatal("Python did not share the kernel lock", e, string(out))
	}
	lane.Save(Record{ID: "owner", Action: "load"})
	release()
	if _, e = lane.Acquire(context.Background(), ""); e == nil {
		t.Fatal("unresolved intent did not block a new owner")
	}
	release, e = lane.Acquire(context.Background(), "owner")
	if e != nil {
		t.Fatal(e)
	}
	if e = lane.Clear("wrong"); e == nil {
		t.Fatal("wrong owner cleared intent")
	}
	lane.Clear("owner")
	release()
}
