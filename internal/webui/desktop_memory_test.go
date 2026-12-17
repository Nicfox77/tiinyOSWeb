package webui

import (
	"bytes"
	"testing"
)

func TestMemoryStream(t *testing.T) {
	data := "data: " + `{"choices":[{"delta":{"reasoning_content":"private","content":"test"}}]}` + "\n\n"
	if streamText(bytes.NewBufferString(data)) != "" {
		t.Fatal("partial stream")
	}
	if streamText(bytes.NewBufferString(data+"data: [DONE]\n\n")) != "test" {
		t.Fatal("wrong text")
	}
}
