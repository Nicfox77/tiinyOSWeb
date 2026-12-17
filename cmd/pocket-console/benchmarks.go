package main

import (
	"context"
	"path/filepath"
	"strings"

	"pocket-console/internal/appadmin"
	"pocket-console/internal/benchmark"
	"pocket-console/internal/webui"
)

func newBenchmarks(provider webui.Provider, models *consoleModels, administration webui.AdministrationManager, private string) (*benchmark.Runner, error) {
	admin, ok := administration.(*consoleAdministration)
	if models == nil || models.managed == nil || !ok || admin == nil || admin.lane == nil {
		return nil, nil
	}
	// The console uses host networking on-device, just like Open WebUI. This
	// fixed application endpoint owns inference exclusion; never use a native
	// management key or accept a browser-supplied endpoint.
	client, err := benchmark.NewClient(appadmin.DefaultGatewayBaseURL, administration.GatewayKey)
	if err != nil {
		return nil, err
	}
	runner, err := benchmark.New(client, filepath.Join(private, "benchmarks"))
	if err != nil {
		return nil, err
	}
	runner.Context = func(ctx context.Context) map[string]string {
		out := map[string]string{"Console": version}
		if snapshot, err := provider.Snapshot(ctx); err == nil {
			d := snapshot.Device
			out["Device"] = d.Name
			out["Firmware"] = d.Firmware
			out["Memory used"] = d.MemoryUsed
			out["Temperature"] = d.Temperature
		} else {
			out["Device readings"] = "Unavailable"
		}
		catalog := models.Models(ctx)
		out["NPU budget"] = catalog.Budget
		resident := []string{}
		for _, m := range catalog.Installed {
			if m.Resident {
				resident = append(resident, m.ID)
			}
		}
		out["Resident models"] = strings.Join(resident, ", ")
		return out
	}
	return runner, nil
}
