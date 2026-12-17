package appadmin

import (
	"encoding/json"
	"testing"
)

func TestRuntimeEvidenceResolvesStaleLifecycleErrorWithoutInventingRunning(t *testing.T) {
	cases := []struct {
		raw, want string
		running   bool
	}{
		{`{"status":"error","containers":[{"status":"running","state":{"Status":"running","Running":true,"Paused":false,"Restarting":false}}]}`, "running", true},
		{`{"status":"running","containers":[{"status":"exited","state":{"Status":"exited","Running":false}}]}`, "stopped", false},
		{`{"status":"running","containers":[{"status":"running","state":{"Status":"running"}}]}`, "unknown", false},
		{`{"status":"running","containers":[{"status":"running","state":{"Status":"exited","Running":true}}]}`, "unknown", false},
		{`{"status":"running","containers":[{"status":"running","state":{"Status":"running","Running":true,"Restarting":true}}]}`, "starting", false},
		{`{"status":"error"}`, "error", false},
		{`{"status":"running","actual_status":"unknown"}`, "unknown", false},
		{`{"status":"error","actual_status":"running"}`, "running", true},
	}
	for _, tc := range cases {
		var s ServiceStatus
		if e := json.Unmarshal([]byte(tc.raw), &s); e != nil {
			t.Fatal(e)
		}
		if s.RuntimeStatus() != tc.want || s.Running() != tc.running {
			t.Errorf("runtime=%s running=%t want=%s %t", s.RuntimeStatus(), s.Running(), tc.want, tc.running)
		}
	}
}
