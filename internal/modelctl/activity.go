package modelctl

import (
	"context"
	"encoding/json"
	"net/http"
)

type Task struct {
	Name    string `json:"task_name"`
	ModelID string `json:"model_id"`
}
type Tasks struct {
	Supported bool
	Items     []Task
}

func (c *Client) Tasks(ctx context.Context) (Tasks, error) {
	var payload struct {
		Tasks []Task `json:"tasks"`
	}
	err := c.request(ctx, http.MethodGet, "/api/v1/tasks", &payload)
	if e, ok := err.(*Error); ok && e.Status == 404 {
		return Tasks{Supported: false}, nil
	}
	if err != nil {
		return Tasks{}, err
	}
	if payload.Tasks == nil {
		return Tasks{}, failure(ErrResponse)
	}
	for i := range payload.Tasks {
		payload.Tasks[i].Name = c.scrub(payload.Tasks[i].Name)
		payload.Tasks[i].ModelID = c.scrub(payload.Tasks[i].ModelID)
	}
	return Tasks{Supported: true, Items: payload.Tasks}, nil
}
func (c *Client) Interrupt(ctx context.Context, id string) error {
	if !validID(id) || c.authorize == nil || c.authorize(ctx, ActionInterrupt, id) != nil {
		return failure(ErrUnauthorized)
	}
	path := modelPath(id, "/interrupt")
	if id == "all" {
		path = "/api/v1/models/interrupt_all"
	}
	var reply struct {
		Success     *bool `json:"success"`
		Interrupted *int  `json:"interrupted"`
	}
	if e := c.request(ctx, http.MethodPost, path, &reply); e != nil {
		return e
	}
	if reply.Success == nil || reply.Interrupted == nil {
		return &Error{Kind: ErrResponse, Ambiguous: true}
	}
	if !*reply.Success || *reply.Interrupted == 0 {
		return failure(ErrNoActive)
	}
	return nil
}
func (c *Client) Storage(ctx context.Context) (int64, int64, error) {
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Total  int64 `json:"total_size_bytes"`
			Unique int64 `json:"total_unique_size_bytes"`
		} `json:"data"`
	}
	if e := c.request(ctx, http.MethodGet, "/api/v1/models/storage", &payload); e != nil {
		return 0, 0, e
	}
	if !payload.Success || payload.Data.Total < 0 || payload.Data.Unique < 0 {
		return 0, 0, failure(ErrResponse)
	}
	return payload.Data.Total, payload.Data.Unique, nil
}

// CancelDownload is explicitly destructive to the selected download's files.
// It never expands cancellation to all services or unrelated agent downloads.
func (c *Client) CancelDownload(ctx context.Context, id string) error {
	if !validID(id) || c.authorize == nil || c.authorize(ctx, ActionCancelDownload, id) != nil {
		return failure(ErrUnauthorized)
	}
	models, e := c.Installed(ctx)
	if e != nil {
		return e
	}
	running, e := c.Running(ctx)
	if e != nil {
		return e
	}
	model, found := findModel(models, id)
	if !found || model.InstalledComplete() || running.resident(id) {
		return failure(ErrRunning)
	}
	return c.request(ctx, http.MethodDelete, modelPath(id, ""), nil)
}

// CancelledDownload is a read-only absence check, not a second delete.
func (c *Client) CancelledDownload(ctx context.Context, id string) (bool, error) {
	var raw json.RawMessage
	if e := c.request(ctx, http.MethodGet, "/api/v1/models/?including_downloading=true", &raw); e != nil {
		return false, e
	}
	var list struct {
		Data []struct {
			ID    string `json:"model_id"`
			Alias string `json:"id"`
		}
	}
	if json.Unmarshal(raw, &list) != nil || list.Data == nil {
		return false, failure(ErrResponse)
	}
	for _, m := range list.Data {
		if m.ID == id || m.Alias == id {
			return false, nil
		}
	}
	return true, nil
}
