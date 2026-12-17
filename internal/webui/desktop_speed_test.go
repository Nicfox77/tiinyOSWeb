package webui

import (
	"pocket-console/internal/benchmark"
	"testing"
	"time"
)

func TestLatestSustained(t *testing.T) {
	at := time.Now()
	decode := 12.3
	sample := benchmark.Sample{Test: "sustained", Metrics: benchmark.Metrics{DecodeTPS: &decode}}
	valid := benchmark.Run{Finished: &at, State: "done", Spec: benchmark.Spec{Model: "fixture", Label: "private"}, Samples: []benchmark.Sample{sample}}
	incomplete := valid
	incomplete.State = "running"
	failed := valid
	failed.Samples = []benchmark.Sample{sample}
	failed.Samples[0].Error = "unconfirmed"
	if latestSustained([]benchmark.Run{incomplete, failed}) != nil {
		t.Fatal("invalid samples selected")
	}
	result := latestSustained([]benchmark.Run{incomplete, failed, valid})
	if len(result) != 4 || result["model"] != "fixture" || result["decode"] != &decode {
		t.Fatal(result)
	}
}
