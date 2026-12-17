package pocketmemory

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccess(t *testing.T) {
	p := filepath.Join(t.TempDir(), File)
	cfg, err := Load(p)
	if err != nil || cfg.Enabled || cfg.Retain || cfg.Allows("") {
		t.Fatal("unsafe defaults")
	}
	key, err := Update(p, "issue", "assistant", Config{})
	if err != nil || key == "" {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), key) {
		t.Fatal("plaintext key")
	}
	if _, err = Update(p, "issue", "Assistant", Config{}); err == nil {
		t.Fatal("duplicate")
	}
	if _, err = Update(p, "configure", "", Config{Enabled: true, Recall: true}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = Load(p)
	if !cfg.Allows(key) || cfg.Allows(strings.Repeat("a", 64)) || !cfg.Recall || cfg.Retain {
		t.Fatal("invalid access")
	}
	Update(p, "revoke", "assistant", Config{})
	cfg, _ = Load(p)
	if cfg.Allows(key) || !cfg.Enabled {
		t.Fatal("revoke")
	}
	Update(p, "configure", "", Config{Retain: true, Recall: true})
	cfg, _ = Load(p)
	if cfg.Retain || cfg.Recall {
		t.Fatal("vault retaining")
	}
}
func TestFileNames(t *testing.T) {
	for _, name := range []string{"file.exe", "dir/a.pdf", "../report.txt", "a\n.txt", "abc\\x.docx"} {
		if _, err := Upload(context.Background(), name, []byte("test")); err == nil {
			t.Fatal(name)
		}
	}
}
