package webui

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Explicitly saved browser items belong to the single administrator. This
// private file is outside both the vendor renderer and the Node bind mount.
type libraryItem struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Body     string `json:"body,omitempty"`
	Revision uint64 `json:"revision"`
	Updated  int64  `json:"updated"`
}

func (s *Server) desktopLibrary(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.libraryMu.Lock()
	defer s.libraryMu.Unlock()
	dir := filepath.Dir(s.modelStoreDir)
	file := filepath.Join(dir, "desktop-library.json")
	failed := func() { http.Error(w, "Pocket library unavailable", 503) }
	var items []libraryItem
	raw, err := os.ReadFile(file)
	if !errors.Is(err, os.ErrNotExist) && (err != nil || len(raw) > 8<<20 || json.Unmarshal(raw, &items) != nil) {
		failed()
		return
	}
	reply := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
	op := r.PostForm.Get("op")
	if op == "list" {
		list := make([]libraryItem, 0, len(items))
		for _, item := range items {
			item.Body = ""
			list = append(list, item)
		}
		reply(list)
		return
	}
	var item libraryItem
	invalid := func() { http.Error(w, "Invalid item", 400) }
	if json.Unmarshal([]byte(r.PostForm.Get("item")), &item) != nil {
		invalid()
		return
	}
	index := -1
	for i, it := range items {
		if it.ID == item.ID {
			index = i
			break
		}
	}
	if op == "get" {
		if index < 0 {
			http.NotFound(w, r)
			return
		}
		reply(items[index])
		return
	}
	if item.ID != "" && (index < 0 || items[index].Revision != item.Revision || items[index].Kind != item.Kind) {
		http.Error(w, "Item changed. Reopen it before editing.", 409)
		return
	}
	switch op {
	case "save":
		switch item.Kind {
		case "note", "agent", "skill":
		case "chat", "task":
			var turns []struct{ Role, Content string }
			if json.Unmarshal([]byte(item.Body), &turns) != nil || len(turns) == 0 || len(turns) > 32 || len(turns)%2 != 0 {
				invalid()
				return
			}
			for i, m := range turns {
				if m.Role != []string{"user", "assistant"}[i%2] || strings.TrimSpace(m.Content) == "" {
					invalid()
					return
				}
			}
		default:
			invalid()
			return
		}
		item.Title = strings.TrimSpace(item.Title)
		if item.Title == "" || len(item.Title) > 512 || strings.TrimSpace(item.Body) == "" || len(item.Body) > 192<<10 {
			invalid()
			return
		}
		if index < 0 {
			if len(items) >= 256 {
				http.Error(w, "Item limit reached", 413)
				return
			}
			var id [16]byte
			rand.Read(id[:])
			item.ID = hex.EncodeToString(id[:])
			item.Revision = 0
		}
		item.Revision++
		item.Updated = time.Now().UnixMilli()
	case "delete":
		if index < 0 || r.PostForm.Get("confirmed") != item.ID {
			invalid()
			return
		}
	default:
		invalid()
		return
	}
	if index >= 0 {
		items = append(items[:index], items[index+1:]...)
	}
	if op == "save" {
		items = append([]libraryItem{item}, items...)
	}
	data, err := json.Marshal(items)
	if err != nil || len(data) > 8<<20 {
		http.Error(w, "Pocket library full", 413)
		return
	}
	tmp, err := os.CreateTemp(dir, ".desktop-library-*")
	if err != nil {
		failed()
		return
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil || closeErr != nil || os.Rename(tmp.Name(), file) != nil {
		failed()
		return
	}
	reply(item)
}
