package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"pocket-console/internal/adminauth"
	"pocket-console/internal/webui"
	"testing"
	"time"
)

func TestModelBrowserFixture(t *testing.T) {
	if os.Getenv("PC_MODELS_BROWSER") != "1" {
		t.Skip("opt-in simulated model browser fixture")
	}
	_, m, _ := fixtureJobs(t)
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	path := filepath.Join(dir, "admin.json")
	if e := adminauth.Provision(path, "model-browser-fixture-password"); e != nil {
		t.Fatal(e)
	}
	port := os.Getenv("PC_MODELS_PORT")
	if port == "" {
		port = "18789"
	}
	origin := "http://127.0.0.1:" + port
	auth, e := adminauth.New(path, []string{origin})
	if e != nil {
		t.Fatal(e)
	}
	ui, e := webui.New(webui.Options{Provider: webui.NewSampleProvider(), Auth: auth, ModelManager: m, Version: "model-browser-simulated"})
	if e != nil {
		t.Fatal(e)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:"+port)
	if e != nil {
		t.Fatal(e)
	}
	server := &http.Server{Handler: ui.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	t.Log(fmt.Sprintf("simulated model fixture ready on loopback %s", port))
	time.Sleep(4 * time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	server.Shutdown(ctx)
}
