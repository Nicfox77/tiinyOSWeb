// Package pocketmemory limits shared memory access to a fixed local Hindsight bank.
package pocketmemory

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"pocket-console/internal/modellane"
)

const API = "http://10.230.78.2:8888"
const Bank = "/v1/default/banks/pocket"
const File = "hindsight-access.json"

type Agent struct {
	Name string
	Hash string `json:",omitempty"`
}
type Config struct {
	Enabled, Recall, Retain bool
	Agents                  []Agent
}

var lock sync.Mutex
var validName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._ -]{0,47}$")
var unavailable = errors.New("memory unavailable")

func Load(path string) (c Config, err error) {
	raw, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		return c, nil
	}
	if e != nil || json.Unmarshal(raw, &c) != nil {
		return Config{}, unavailable
	}
	return c, nil
}
func hash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func (c Config) Allows(key string) bool {
	if len(key) != 64 {
		return false
	}
	digest := hash(key)
	for _, a := range c.Agents {
		if subtle.ConstantTimeCompare([]byte(a.Hash), []byte(digest)) == 1 {
			return true
		}
	}
	return false
}
func Update(path, op, name string, settings Config) (string, error) {
	lock.Lock()
	defer lock.Unlock()
	c, err := Load(path)
	if err != nil {
		return "", err
	}
	var key string
	switch op {
	case "configure":
		c.Enabled, c.Recall, c.Retain = settings.Enabled, settings.Enabled && settings.Recall, settings.Enabled && settings.Retain
	case "issue":
		if !validName.MatchString(name) || len(c.Agents) >= 32 {
			return "", unavailable
		}
		for _, a := range c.Agents {
			if strings.EqualFold(name, a.Name) {
				return "", unavailable
			}
		}
		var b [32]byte
		rand.Read(b[:])
		key = hex.EncodeToString(b[:])
		c.Agents = append(c.Agents, Agent{name, hash(key)})
	case "revoke":
		for i, a := range c.Agents {
			if a.Name == name {
				c.Agents = append(c.Agents[:i], c.Agents[i+1:]...)
				break
			}
		}
	default:
		return "", unavailable
	}
	return key, modellane.Save(path, c)
}

var client = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{MaxConnsPerHost: 6}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func call(ctx context.Context, path, ct string, body io.Reader, out any) error {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, API+Bank+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", ct)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return unavailable
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(out)
}

type Stats struct {
	Memories  int `json:"total_nodes"`
	Documents int `json:"total_documents"`
	Pending   int `json:"pending_operations"`
	Failed    int `json:"failed_operations"`
}

func Status(ctx context.Context) (s Stats, err error) { err = call(ctx, "/stats", "", nil, &s); return }
func Upload(ctx context.Context, name string, data []byte) (string, error) {
	if len(data) == 0 || len(data) > 8<<20 || len(name) > 200 || strings.ContainsAny(name, "\r\n/\\\x00") {
		return "", unavailable
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt", ".md", ".pdf", ".docx", ".pptx", ".csv", ".xlsx", ".html", ".json":
	default:
		return "", unavailable
	}
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	if err := form.WriteField("request", `{"async":true}`); err != nil {
		return "", err
	}
	part, err := form.CreateFormFile("files", name)
	if err != nil {
		return "", err
	}
	if _, err = part.Write(data); err != nil {
		return "", err
	}
	if err = form.Close(); err != nil {
		return "", err
	}
	var reply struct {
		IDs []string `json:"operation_ids"`
	}
	if call(ctx, "/files/retain", form.FormDataContentType(), &buf, &reply) != nil || len(reply.IDs) != 1 {
		return "", unavailable
	}
	return reply.IDs[0], nil
}
func Recall(ctx context.Context, query string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if len(query) > 8192 {
		query = query[:8192]
	}
	body, _ := json.Marshal(map[string]any{"query": query, "budget": "low", "max_tokens": 700})
	var reply struct{ Results []struct{ Text string } }
	if err := call(ctx, "/memories/recall", "application/json", bytes.NewReader(body), &reply); err != nil {
		return nil, err
	}
	var results []string
	n := 0
	for _, item := range reply.Results {
		if item.Text != "" && n+len(item.Text) < 5000 {
			results = append(results, item.Text)
			n += len(item.Text)
		}
		if len(results) == 8 {
			break
		}
	}
	return results, nil
}
func Retain(ctx context.Context, question, answer string) error {
	if question == "" || answer == "" {
		return unavailable
	}
	body, _ := json.Marshal(map[string]any{"async": true, "items": []any{map[string]string{"content": "User: " + question + "\nAssistant: " + answer, "context": "TiinyOS chat"}}})
	var result struct{ Success bool }
	if call(ctx, "/memories", "application/json", bytes.NewReader(body), &result) != nil || !result.Success {
		return unavailable
	}
	return nil
}
