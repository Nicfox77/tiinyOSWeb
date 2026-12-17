package devicectl

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strings"
	"time"
)

var vaultTypes = map[string]string{
	".txt": "text/plain", ".md": "text/markdown", ".html": "text/html", ".csv": "text/csv", ".pdf": "application/pdf", ".doc": "application/msword", ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", ".xls": "application/vnd.ms-excel",
}

// VaultUpload uses the desktop single-source contract. Never request immediate
// vectorization or retry a write after an uncertain response.
func (c *Client) VaultUpload(ctx context.Context, device, name string, content []byte) (string, error) {
	failure := errors.New("vault upload unconfirmed")
	media := vaultTypes[strings.ToLower(filepath.Ext(name))]
	if media == "" || device == "" || len(content) == 0 || len(content) > 8<<20 || len(name) > 240 || strings.HasPrefix(name, ".") || strings.ContainsAny(name, "/\"\\") || strings.IndexFunc(name, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return "", failure
	}
	var id [16]byte
	rand.Read(id[:])
	source := "file-" + hex.EncodeToString(id[:])
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	form.WriteField("source_id", source)
	form.WriteField("timestamp", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
	form.WriteField("finalize_now", "false")
	part, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="files"; filename="` + name + `"`}, "Content-Type": {media}})
	if err != nil {
		return "", failure
	}
	part.Write(content)
	form.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/kb/upload/stream", &body)
	if err != nil {
		return "", failure
	}
	key := c.key
	if c.keyProvider != nil {
		key, err = c.keyProvider()
	}
	if err != nil || key == "" {
		return "", failure
	}
	req.Host = "api.tiiny"
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Device-Id", device)
	req.Header.Set("Accept", "text/event-stream")
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return "", failure
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return "", failure
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 4<<20))
	event := ""
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			event = ""
			continue
		}
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(line[6:])
			if event == "error" {
				return "", failure
			}
		}
		if (event == "done" || event == "complete") && strings.HasPrefix(line, "data:") {
			var receipt struct {
				Success  bool
				Source   string `json:"source_id"`
				Filename string
			}
			if json.Unmarshal([]byte(line[5:]), &receipt) != nil || !receipt.Success || receipt.Source != source || receipt.Filename != name {
				return "", failure
			}
			return source, nil
		}
	}
	return "", failure
}
