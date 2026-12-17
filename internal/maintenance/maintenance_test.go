package maintenance

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"pocket-console/internal/adminauth"
	"regexp"
	"strings"
	"testing"
	"time"
)

func signedFixture(t *testing.T, component string) ([]byte, ed25519.PublicKey) {
	t.Helper()
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	b := make([]byte, 64)
	copy(b, []byte{127, 'E', 'L', 'F', 2, 1})
	b[18] = 183
	sum := sha256.Sum256(b)
	manifest, _ := json.Marshal(Release{component, "fixture-1", hex.EncodeToString(sum[:]), len(b)})
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, v := range []struct {
		n string
		b []byte
	}{{"manifest.json", manifest}, {"signature", ed25519.Sign(key, manifest)}, {"binary", b}} {
		w, _ := z.Create(v.n)
		w.Write(v.b)
	}
	z.Close()
	return buf.Bytes(), pub
}
func TestReleaseRequiresPublisherSignatureAndExactARM64Payload(t *testing.T) {
	raw, pub := signedFixture(t, "console")
	r, b, e := VerifyRelease(raw, pub)
	if e != nil || r.Component != "console" || len(b) != 64 {
		t.Fatal(e)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, _, e = VerifyRelease(raw, other); e == nil {
		t.Fatal("untrusted publisher accepted")
	}
	if _, _, e = VerifyRelease(append([]byte{}, raw[:len(raw)/2]...), pub); e == nil {
		t.Fatal("truncated package accepted")
	}
	bad, pub := signedFixture(t, "shell")
	if _, _, e = VerifyRelease(bad, pub); e == nil {
		t.Fatal("arbitrary component accepted")
	}
}
func TestBackupEncryptionAuthenticatesPasswordHeaderAndPayload(t *testing.T) {
	const password = "fixture-backup-passphrase-only"
	plain := []byte("private credential fixture")
	raw, e := SealBackup(plain, password)
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(raw, plain) {
		t.Fatal("plaintext backup persisted")
	}
	opened, e := OpenBackup(raw, password)
	if e != nil || !bytes.Equal(opened, plain) {
		t.Fatal("backup round trip", e)
	}
	if _, e = OpenBackup(raw, "wrong-fixture-password"); e == nil {
		t.Fatal("wrong password accepted")
	}
	for _, index := range []int{0, 20, 45, len(raw) - 1} {
		altered := bytes.Clone(raw)
		altered[index] ^= 1
		if _, e = OpenBackup(altered, password); e == nil {
			t.Fatalf("tampering accepted at %d", index)
		}
	}
}

func TestIndependentLoginOriginCSRFAndSingleUseAction(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	admin := filepath.Join(dir, "admin.json")
	const password = "fixture-maintenance-password"
	if e := adminauth.Provision(admin, password); e != nil {
		t.Fatal(e)
	}
	_, pub := signedFixture(t, "console")
	s, e := New(Config{Store: dir, Helper: "/fixture/helper.py", AdminFile: admin, PublicOrigins: []string{"http://maintenance.test"}, PublisherKey: pub}, "fixture")
	if e != nil {
		t.Fatal(e)
	}
	started, release := make(chan struct{}), make(chan struct{})
	s.run = func(_ context.Context, action, target, id string) ([]byte, error) {
		if action == "status" {
			return []byte(`{"state":"fixture only"}`), nil
		}
		close(started)
		<-release
		return []byte(`{"Message":"Verified fixture"}`), nil
	}
	call := func(method, path, origin string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://maintenance.test"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		return w
	}
	w := call("GET", "/maintenance/", "", nil, nil)
	if w.Code != 303 || w.Header().Get("Location") != "/maintenance/login" {
		t.Fatal("recovery page not independently protected")
	}
	w = call("GET", "/maintenance/login", "", nil, nil)
	pattern := regexp.MustCompile(`name="csrf" value="([^"]+)"`)
	csrf := pattern.FindStringSubmatch(w.Body.String())[1]
	cookie := w.Result().Cookies()[0]
	if cookie.Path != "/maintenance" || cookie.Name == "pc-login" {
		t.Fatal("recovery login collides with console")
	}
	if !strings.Contains(w.Body.String(), `action="/maintenance/login"`) {
		t.Fatal("recovery form points at main login")
	}
	w = call("POST", "/maintenance/login", "http://evil.test", url.Values{"csrf": {csrf}, "password": {password}}, cookie)
	if w.Code != 403 {
		t.Fatal("cross-origin login accepted")
	}
	w = call("POST", "/maintenance/login", "http://maintenance.test", url.Values{"csrf": {csrf}, "password": {password}}, cookie)
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, c := range w.Result().Cookies() {
		if strings.Contains(c.Name, "session") {
			cookie = c
		}
	}
	w = call("GET", "/maintenance/", "", nil, cookie)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	csrf = pattern.FindStringSubmatch(w.Body.String())[1]
	nonces := regexp.MustCompile(`name="nonce" value="([^"]+)"`).FindAllStringSubmatch(w.Body.String(), -1)
	nonce := nonces[2][1]
	values := url.Values{"csrf": {csrf}, "action": {"restart"}, "target": {"console"}, "confirmed": {"console"}, "nonce": {nonce}, "current": {password}}
	invalid := url.Values{}
	for k, v := range values {
		invalid[k] = v
	}
	invalid.Set("csrf", "bad")
	if w = call("POST", "/maintenance/action", "http://maintenance.test", invalid, cookie); w.Code != 403 {
		t.Fatal("invalid CSRF accepted")
	}
	w = call("POST", "/maintenance/action", "http://maintenance.test", values, cookie)
	if w.Code != 303 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("fixed worker not invoked")
	}
	if w = call("POST", "/maintenance/action", "http://maintenance.test", values, cookie); w.Code != 409 {
		t.Fatal("confirmation replay accepted")
	}
	close(release)
	until := time.Now().Add(time.Second)
	for time.Now().Before(until) {
		s.mu.Lock()
		busy := s.busy
		s.mu.Unlock()
		if !busy {
			break
		}
		time.Sleep(time.Millisecond)
	}
	// A console cookie cannot authenticate to the independent recovery process.
	if w = call("GET", "/maintenance/", "", nil, &http.Cookie{Name: "pc-session", Value: cookie.Value}); w.Code != 303 {
		t.Fatal("console cookie accepted by maintenance")
	}
	w = call("GET", "/maintenance/diagnostics", "", nil, cookie)
	b, _ := io.ReadAll(w.Result().Body)
	if !json.Valid(b) || strings.Contains(string(b), password) {
		t.Fatal("diagnostics leaked credentials")
	}
}

type forbiddenBody struct{}

func (forbiddenBody) Read([]byte) (int, error) { panic("unauthenticated upload body was read") }
func TestBackupPlaintextUsesMemoryAndPrivatePipes(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	admin := filepath.Join(dir, "admin.json")
	if e := adminauth.Provision(admin, "fixture-maintenance-password"); e != nil {
		t.Fatal(e)
	}
	_, pub := signedFixture(t, "console")
	s, e := New(Config{Store: dir, Helper: "/fixture/agent.py", AdminFile: admin, PublicOrigins: []string{"http://maintenance.test"}, PublisherKey: pub}, "fixture")
	if e != nil {
		t.Fatal(e)
	}
	r := httptest.NewRequest("POST", "http://maintenance.test/maintenance/action", forbiddenBody{})
	r.Header.Set("Origin", "http://maintenance.test")
	r.Header.Set("Content-Type", "multipart/form-data; boundary=fixture")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("upload read before authentication", w.Code)
	}
	raw := []byte("fixture private backup archive")
	const phrase = "fixture-only-backup-passphrase"
	id := strings.Repeat("a", 32)
	os.MkdirAll(filepath.Join(dir, "work", id), 0700)
	s.run = func(ctx context.Context, action, target, id string) ([]byte, error) {
		if action == "snapshot" {
			return raw, nil
		}
		if action == "restore" {
			b, ok := ctx.Value(restoreDataKey{}).([]byte)
			if !ok || !bytes.Equal(b, raw) {
				t.Fatal("restore did not pass its plaintext through private process input")
			}
			return []byte(`{}`), nil
		}
		t.Fatal("unexpected helper operation")
		return nil, nil
	}
	s.jobs = []Job{{ID: id, State: "working"}}
	s.execute(id, "backup", "console-config", phrase, nil)
	encrypted, e := os.ReadFile(filepath.Join(dir, "work", id, "backup.pcbackup"))
	if e != nil {
		t.Fatal(e)
	}
	plain, e := OpenBackup(encrypted, phrase)
	if e != nil || !bytes.Equal(plain, raw) {
		t.Fatal("encrypted backup failed", e)
	}
	s.execute(id, "restore", "console-config", phrase, encrypted)
	for _, name := range []string{"snapshot.plain", "restore.plain"} {
		if _, e := os.Stat(filepath.Join(dir, "work", id, name)); !os.IsNotExist(e) {
			t.Fatal("plaintext archive persisted outside encrypted storage")
		}
	}
	jobs, _ := os.ReadFile(filepath.Join(dir, "jobs.json"))
	if bytes.Contains(jobs, raw) || bytes.Contains(jobs, []byte(phrase)) {
		t.Fatal("backup plaintext or passphrase reached the operation journal")
	}
	s.jobs = nil
	if len(s.backups()) != 1 {
		t.Fatal("saved backup disappeared when activity history was trimmed")
	}
	s.execute(strings.Repeat("b", 32), "remove-backup", id, "", nil)
	if len(s.backups()) != 0 {
		t.Fatal("explicit device-backup removal did not remove its archive")
	}
}

func TestSaveLongHistoryCompletion(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := Server{cfg: Config{Store: dir}, jobs: make([]Job, 90)}
	for i := range s.jobs {
		s.jobs[i] = Job{Message: strings.Repeat("x", 160), State: "completed"}
	}
	s.jobs[0].State = "working"
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "jobs.json")
	if _, err := adminauth.ReadPrivate(path); err == nil {
		t.Fatal("credential limit widened")
	}
	s.jobs[0].State = "completed"
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	raw, err := readPrivateSized(path, 256<<10)
	if err != nil || bytes.Contains(raw, []byte("working")) {
		t.Fatalf("completion not saved: %v", err)
	}
}
