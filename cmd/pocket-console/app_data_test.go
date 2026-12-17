package main

import (
	"os"
	"path/filepath"
	"testing"

	"pocket-console/internal/appadmin"
)

func TestAppDataInitializationPreservesFilesAndRejectsLinks(t *testing.T) {
	root := t.TempDir()
	_ = os.Chmod(root, 0700)
	m := &consoleAdministration{appDataDir: root}
	spec := appadmin.CustomApp{ID: "community-data-test", Image: "nginx:1.28.0-alpine", HostPort: 18091, ContainerPort: 80, DataPath: "/data", OwnerUID: os.Getuid(), OwnerGID: os.Getgid()}
	if e := m.initializeAppData(spec); e != nil {
		t.Fatal(e)
	}
	marker := filepath.Join(root, spec.ID, "retained.txt")
	_ = os.WriteFile(marker, []byte("retained data"), 0600)
	if e := m.initializeAppData(spec); e != nil {
		t.Fatal(e)
	}
	raw, _ := os.ReadFile(marker)
	if string(raw) != "retained data" {
		t.Fatal("initialization changed data")
	}
	external := t.TempDir()
	spec.ID = "community-link"
	if e := os.Symlink(external, filepath.Join(root, spec.ID)); e != nil {
		t.Fatal(e)
	}
	if m.initializeAppData(spec) == nil {
		t.Fatal("followed a data directory symlink")
	}
	_ = os.Chmod(root, 0755)
	if m.appDataDirectoryReady() {
		t.Fatal("public app data root was accepted")
	}
}
