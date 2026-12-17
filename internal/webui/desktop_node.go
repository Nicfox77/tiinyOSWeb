package webui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"time"

	"pocket-console/internal/appadmin"
	"pocket-console/internal/benchmark"
)

type mainCall struct {
	Partial bool            `json:"-"`
	Op      string          `json:"op"`
	Key     string          `json:"key,omitempty"`
	Model   string          `json:"model,omitempty"`
	Arg     json.RawMessage `json:"arg,omitempty"`
	Week    json.RawMessage `json:"week,omitempty"`
	Agents  json.RawMessage `json:"agents,omitempty"`
	Data    any             `json:"data,omitempty"`
}
type mainReply struct {
	Result json.RawMessage `json:"result"`
	Infer  *struct {
		Model    string
		Messages []benchmark.Message
	} `json:"infer"`
}

var documentNonce = regexp.MustCompile("^[0-9a-f]{32}$")

func (s *Server) mainSocket() string {
	return filepath.Join(filepath.Dir(s.modelStoreDir), "desktop-services", "main.sock")
}

// Only a submit call may request one gateway stream. The inference envelope
// never goes to the browser and the runtime never receives a credential.
func (s *Server) desktopMain(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	fail := func() { http.Error(w, "Desktop service unavailable", 503) }
	nonce := r.PostForm.Get("document")
	if !documentNonce.MatchString(nonce) {
		http.Error(w, "Invalid document", 400)
		return
	}
	key := sha256.Sum256([]byte(s.auth.CSRF(r) + ":" + nonce))
	call := mainCall{Key: hex.EncodeToString(key[:]), Op: r.PostForm.Get("op"), Arg: json.RawMessage(r.PostForm.Get("arg"))}
	if !json.Valid(call.Arg) || len(call.Arg) > 96<<10 {
		http.Error(w, "Invalid input", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 54*time.Second)
	defer cancel()
	var gateway *benchmark.Client
	switch call.Op {
	case "open", "submit":
		if s.administration == nil {
			fail()
			return
		}
		var err error
		gateway, err = benchmark.NewClient(appadmin.DefaultGatewayBaseURL, s.administration.GatewayKey)
		if err != nil {
			fail()
			return
		}
		if call.Op == "open" {
			models, _, err := s.desktopModels(ctx, gateway)
			if err != nil || len(models) == 0 {
				fail()
				return
			}
			call.Model = models[0].ID
		}
	case "read", "new", "ping", "transcript":
	case "dashboard", "storage", "catalog", "agents", "vault":
		if err := s.mainData(ctx, &call); err != nil {
			fail()
			return
		}
	default:
		http.Error(w, "Unsupported operation", 400)
		return
	}
	dialer := net.Dialer{Timeout: time.Second}
	socket, err := dialer.DialContext(ctx, "unix", s.mainSocket())
	if err != nil {
		fail()
		return
	}
	defer socket.Close()
	stop := context.AfterFunc(ctx, func() { socket.Close() })
	defer stop()
	socket.SetDeadline(time.Now().Add(10 * time.Second))
	if json.NewEncoder(socket).Encode(call) != nil {
		fail()
		return
	}
	decoder := json.NewDecoder(io.LimitReader(socket, 12<<20))
	var reply mainReply
	if decoder.Decode(&reply) != nil || len(reply.Result) == 0 {
		fail()
		return
	}
	if reply.Infer != nil {
		var submit struct {
			ModelChoiceID string `json:"modelChoiceId"`
		}
		if call.Op != "submit" || json.Unmarshal(call.Arg, &submit) != nil || submit.ModelChoiceID != reply.Infer.Model {
			fail()
			return
		}
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	if call.Partial {
		w.Header().Set("X-Pocket-Partial", "true")
	}
	encoder := json.NewEncoder(w)
	if encoder.Encode(reply.Result) != nil || reply.Infer == nil {
		return
	}
	_ = http.NewResponseController(w).Flush()
	socket.SetDeadline(time.Now().Add(52 * time.Second))
	question, retain := s.withMemory(ctx, reply.Infer.Messages)
	var transcript bytes.Buffer
	var out io.Writer = socket
	if retain {
		out = io.MultiWriter(socket, &transcript)
	}
	err = gateway.StreamChat(ctx, reply.Infer.Model, reply.Infer.Messages, out)
	_ = socket.(*net.UnixConn).CloseWrite()
	var ended mainReply
	if decoder.Decode(&ended) != nil || err != nil {
		_ = encoder.Encode(map[string]bool{"ok": false})
		return
	}
	if retain {
		s.remember(ctx, question, streamText(&transcript))
	}
	_ = encoder.Encode(ended.Result)
}

func (s *Server) mainData(ctx context.Context, call *mainCall) error {
	live, ok := s.provider.(*snapshotCache).source.(*LiveProvider)
	missing := errors.New("desktop data unavailable")
	if !ok {
		return missing
	}
	reader, ok := live.client.(interface {
		WeeklyUsage(context.Context, string, bool) (json.RawMessage, error)
		DesktopReport(context.Context, string) (any, error)
	})
	if !ok {
		return missing
	}
	if call.Op == "agents" || call.Op == "vault" {
		directory, ok := live.client.(interface {
			DesktopDirectory(context.Context, string, json.RawMessage) (json.RawMessage, error)
		})
		if !ok {
			return missing
		}
		data, err := directory.DesktopDirectory(ctx, call.Op, call.Arg)
		call.Data = data
		return err
	}
	var arg string
	if json.Unmarshal(call.Arg, &arg) != nil {
		return missing
	}
	switch call.Op {
	case "dashboard":
		call.Week, _ = reader.WeeklyUsage(ctx, arg, false)
		call.Agents, _ = reader.WeeklyUsage(ctx, arg, true)
		if call.Week == nil && call.Agents == nil {
			return missing
		}
	case "storage":
		if arg != "agents" && arg != "models" && arg != "overview" {
			return missing
		}
		report, err := reader.DesktopReport(ctx, arg)
		if err != nil {
			return err
		}
		fields, ok := report.(map[string]any)
		if !ok {
			return missing
		}
		if arg == "models" {
			call.Data = map[string]any{"data": fields["value"], "success": true}
		} else {
			status := "ok"
			if fields["partial"] == true {
				call.Partial = true
				status = "warn"
			}
			call.Data = map[string]any{"data": fields["value"], "status": status}
		}
	case "catalog":
		data, err := reader.DesktopReport(ctx, "catalog")
		if err != nil {
			return err
		}
		call.Data = data
	}
	return nil
}
