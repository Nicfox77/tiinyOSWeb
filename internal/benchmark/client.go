// Package benchmark runs bounded text benchmarks through the existing serialized
// application API. It never calls native inference or model-control endpoints.
package benchmark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Model struct {
	ID string `json:"id"`
}

type Request struct {
	Model       string          `json:"model"`
	MaxTokens   int             `json:"max_tokens"`
	Messages    []Message       `json:"messages"`
	Template    map[string]bool `json:"chat_template_kwargs"`
	Temperature float64         `json:"temperature"`
	Stream      bool            `json:"stream"`
}
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Pointer fields preserve the distinction between absent measurements and zero.
type Metrics struct {
	PromptTokens    *int     `json:"prompt_tokens"`
	OutputTokens    *int     `json:"output_tokens"`
	CachedTokens    *int     `json:"cached_tokens"`
	ReasoningTokens *int     `json:"reasoning_tokens"`
	PrefillTPS      *float64 `json:"prefill_tok_s"`
	DecodeTPS       *float64 `json:"decode_tok_s"`
	PrefillMS       *float64 `json:"prefill_ms"`
	EstimatedTTFT   *float64 `json:"estimated_ttft_s"`
	WallSeconds     float64  `json:"wall_s"`
	FinishReason    string   `json:"finish_reason,omitempty"`
}

type Backend interface {
	Models(context.Context) ([]Model, error)
	Complete(context.Context, Request) (Metrics, error)
}

type Client struct {
	base string
	key  func() (string, error)
	http *http.Client
}

func NewClient(base string, key func() (string, error)) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || key == nil {
		return nil, errors.New("invalid benchmark application API configuration")
	}
	return &Client{base: strings.TrimRight(base, "/"), key: key, http: &http.Client{
		// Eight serialized requests can each spend up to four minutes upstream.
		Timeout:       35 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (c *Client) request(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var input io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		input = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, input)
	if err != nil {
		return nil, errors.New("benchmark request could not be prepared")
	}
	key, err := c.key()
	if err != nil || strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("application API credential unavailable")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("application API connection failed; inspect Tasks before another run")
	}
	return resp, nil
}
func (c *Client) call(ctx context.Context, method, path string, body any, out any) error {
	resp, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("application API returned HTTP %d; no request was retried", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(raw) > 2<<20 {
		return errors.New("application API response incomplete or too large")
	}
	if json.Unmarshal(raw, out) != nil {
		return errors.New("application API returned an invalid response")
	}
	return nil
}

func (c *Client) Models(ctx context.Context) ([]Model, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var payload struct {
		Data []struct {
			ID     string `json:"id"`
			Pocket struct {
				Ready bool `json:"ready"`
				Chat  bool `json:"chat"`
			} `json:"ainode_pocket"`
		} `json:"data"`
	}
	if err := c.call(ctx, "GET", "/models?loaded=1", nil, &payload); err != nil {
		return nil, err
	}
	models := []Model{}
	for _, m := range payload.Data {
		// Fail closed if a generic endpoint lacks the gateway's capability flags.
		if m.ID != "" && m.Pocket.Ready && m.Pocket.Chat {
			models = append(models, Model{ID: m.ID})
		}
	}
	return models, nil
}

func (c *Client) Complete(ctx context.Context, req Request) (Metrics, error) {
	var payload struct {
		Model   string `json:"model"`
		Choices []struct {
			FinishReason string          `json:"finish_reason"`
			Message      json.RawMessage `json:"message"`
		} `json:"choices"`
		Usage struct {
			Prompt        *int `json:"prompt_tokens"`
			Completion    *int `json:"completion_tokens"`
			PromptDetails struct {
				Cached *int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CompletionDetails struct {
				Reasoning *int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
		Timings struct {
			PromptN    *int     `json:"prompt_n"`
			PredictedN *int     `json:"predicted_n"`
			PromptTPS  *float64 `json:"prompt_per_second"`
			DecodeTPS  *float64 `json:"predicted_per_second"`
			PromptMS   *float64 `json:"prompt_ms"`
			TokenMS    *float64 `json:"predicted_per_token_ms"`
		} `json:"timings"`
	}
	start := time.Now()
	err := c.call(ctx, "POST", "/chat/completions", req, &payload)
	m := Metrics{WallSeconds: time.Since(start).Seconds()}
	if err != nil {
		return m, err
	}
	if len(payload.Choices) != 1 || len(payload.Choices[0].Message) == 0 || string(payload.Choices[0].Message) == "null" || (payload.Model != "" && payload.Model != req.Model) {
		return m, errors.New("application API did not confirm a completion for the selected model")
	}
	m.PromptTokens, m.OutputTokens = payload.Usage.Prompt, payload.Usage.Completion
	if m.PromptTokens == nil {
		m.PromptTokens = payload.Timings.PromptN
	}
	if m.OutputTokens == nil {
		m.OutputTokens = payload.Timings.PredictedN
	}
	m.CachedTokens, m.ReasoningTokens = payload.Usage.PromptDetails.Cached, payload.Usage.CompletionDetails.Reasoning
	m.PrefillTPS, m.DecodeTPS, m.PrefillMS = payload.Timings.PromptTPS, payload.Timings.DecodeTPS, payload.Timings.PromptMS
	m.FinishReason = payload.Choices[0].FinishReason
	if payload.Timings.PromptMS != nil && payload.Timings.TokenMS != nil {
		v := (*payload.Timings.PromptMS + *payload.Timings.TokenMS) / 1000
		m.EstimatedTTFT = &v
	}
	return m, nil
}

// Chat only uses an already loaded text model via the serialized application gateway.
func (c *Client) Chat(ctx context.Context, model string, messages []Message) (string, error) {
	if err := c.validateChat(ctx, model, messages); err != nil {
		return "", err
	}
	var result struct {
		Model   string
		Choices []struct {
			Message Message
			Finish  string `json:"finish_reason"`
		}
	}
	req := Request{Model: model, Messages: messages, MaxTokens: 1024, Temperature: 0.6, Template: map[string]bool{"enable_thinking": false}}
	if err := c.call(ctx, "POST", "/chat/completions", req, &result); err != nil {
		return "", err
	}
	if (result.Model != "" && result.Model != model) || len(result.Choices) != 1 || result.Choices[0].Message.Content == "" || len(result.Choices[0].Message.Content) > 65536 {
		return "", errors.New("chat response unavailable")
	}
	answer := result.Choices[0].Message.Content
	if result.Choices[0].Finish == "length" {
		answer += "\n\n[Response reached the 1024-token limit.]"
	}
	return answer, nil
}

func (c *Client) validateChat(ctx context.Context, model string, messages []Message) error {
	if model == "" || len(messages) == 0 || len(messages) > 31 || len(messages)%2 == 0 {
		return errors.New("invalid chat")
	}
	size := 0
	for i, m := range messages {
		size += len(m.Content)
		if m.Role != []string{"user", "assistant"}[i%2] || strings.TrimSpace(m.Content) == "" || size > 65536 {
			return errors.New("invalid message")
		}
	}
	models, err := c.Models(ctx)
	if err != nil {
		return err
	}
	allowed := false
	for _, m := range models {
		if m.ID == model {
			allowed = true
		}
	}
	if !allowed {
		return errors.New("chat model unavailable")
	}
	return nil
}

// StreamChat passes only text messages to the serialized Pocket gateway.
// TiinyOS adds an empty system prefix on plain text requests.
func (c *Client) StreamChat(ctx context.Context, model string, messages []Message, out io.Writer) error {
	if len(messages) > 0 && messages[0].Role == "system" && messages[0].Content == "" {
		messages = messages[1:]
	}
	if err := c.validateChat(ctx, model, messages); err != nil {
		return err
	}
	req := Request{Model: model, Messages: messages, Stream: true, MaxTokens: 1024, Temperature: 0.6, Template: map[string]bool{"enable_thinking": false}}
	resp, err := c.request(ctx, "POST", "/chat/completions", req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return errors.New("gateway stream not confirmed")
	}
	_, err = io.Copy(out, io.LimitReader(resp.Body, 4<<20))
	return err
}
