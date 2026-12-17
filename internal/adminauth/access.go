package adminauth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type SessionInfo struct {
	ID, Browser, Created, Expires string
	Current                       bool
}

func boundedAgent(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		return r
	}, s)
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}
func verifyPassword(password string, c Credential) bool {
	if len(password) > 1024 {
		return false
	}
	hash, e := pbkdf2.Key(sha256.New, password, c.Salt, c.Iterations, 32)
	return e == nil && subtle.ConstantTimeCompare(hash, c.Hash) == 1
}

// Reauthenticate uses the same bounded attempt budget as login.
func (a *Auth) Reauthenticate(r *http.Request, password string) bool {
	if !a.permitLogin(r) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return verifyPassword(password, a.credential)
}
func (a *Auth) Sessions(r *http.Request) []SessionInfo {
	current := ""
	if c, e := a.cookie(r, sessionCookie); e == nil {
		current = digest(c.Value)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []SessionInfo{}
	for id, s := range a.sessions {
		if time.Now().After(s.expires) {
			delete(a.sessions, id)
			continue
		}
		out = append(out, SessionInfo{ID: id, Browser: s.agent, Created: s.created.Format(time.RFC3339), Expires: s.expires.Format(time.RFC3339), Current: id == current})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created > out[j].Created })
	return out
}
func (a *Auth) RevokeOthers(r *http.Request) {
	c, e := a.cookie(r, sessionCookie)
	if e != nil {
		return
	}
	current := digest(c.Value)
	a.mu.Lock()
	defer a.mu.Unlock()
	for id := range a.sessions {
		if id != current {
			delete(a.sessions, id)
		}
	}
}
func (a *Auth) Revoke(id string) { a.mu.Lock(); defer a.mu.Unlock(); delete(a.sessions, id) }

// ChangePassword atomically replaces the hash and revokes every session. Caller
// must already have passed CSRF/authentication; current password is checked here.
func (a *Auth) ChangePassword(r *http.Request, current, next string) error {
	if len(next) < 16 || len(next) > 1024 {
		return errors.New("Use 16–1024 bytes for the new console password.")
	}
	if !a.permitLogin(r) {
		return errors.New("Too many attempts. Try again in one minute.")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !verifyPassword(current, a.credential) {
		return errors.New("Current console password is incorrect.")
	}
	if _, e := ReadPrivate(a.path); e != nil {
		return errors.New("The private password record is unavailable.")
	}
	salt := make([]byte, 32)
	if _, e := rand.Read(salt); e != nil {
		return e
	}
	hash, e := pbkdf2.Key(sha256.New, next, salt, iterations, 32)
	if e != nil {
		return e
	}
	credential := Credential{1, salt, hash, iterations}
	f, e := os.CreateTemp(filepath.Dir(a.path), ".admin-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		e = json.NewEncoder(f).Encode(credential)
	}
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if e = os.Rename(f.Name(), a.path); e != nil {
		return e
	}
	a.credential = credential
	a.sessions = map[string]session{}
	// The new file is active even if directory sync fails; sessions stay revoked.
	dir, e := os.Open(filepath.Dir(a.path))
	if e == nil {
		e = dir.Sync()
		dir.Close()
	}
	return e
}

// ReplacePrivate updates an existing private value atomically, or creates a new
// one within a private directory. Used for owner-managed credential handover.
func ReplacePrivate(path string, raw []byte) error {
	return replacePrivate(path, raw, 16384)
}

// ReplaceHistory keeps the maintenance history within its startup read budget.
// Credential records retain the smaller ReadPrivate limit.
func ReplaceHistory(path string, raw []byte) error {
	if len(raw) > 256<<10 {
		return errors.New("maintenance history exceeds size limit")
	}
	return replacePrivate(path, raw, 256<<10)
}

func replacePrivate(path string, raw []byte, limit int64) error {
	dir := filepath.Dir(path)
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return errors.New("Private credential directory is unavailable")
	}
	if _, e := os.Lstat(path); e == nil {
		if _, e = readPrivateLimit(path, limit); e != nil {
			return e
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	f, e := os.CreateTemp(dir, ".credential-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = f.Chmod(0600); e == nil {
		_, e = f.Write(raw)
	}
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	d, e := os.Open(dir)
	if e == nil {
		e = d.Sync()
		d.Close()
	}
	return e
}
