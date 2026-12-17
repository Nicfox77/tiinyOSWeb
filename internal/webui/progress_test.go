package webui

import (
	"bytes"
	"strings"
	"testing"
)

func TestDownloadProgressRendersNumbersInsteadOfPointers(t *testing.T) {
	for _, tc := range []struct {
		label string
		value *float64
		want  string
	}{{"unknown", nil, ""}, {"zero", new(float64(0)), "0%"}, {"rounded", new(float64(42.6)), "43%"}, {"complete", new(float64(100)), "100%"}} {
		t.Run(tc.label, func(t *testing.T) {
			tmpl, e := parseFragments()
			if e != nil {
				t.Fatal(e)
			}
			var b bytes.Buffer
			e = tmpl.ExecuteTemplate(&b, "model-controls", view{ModelCatalog: &ModelCatalog{Jobs: []ModelJob{{Action: "download", ModelID: "example/model", Progress: tc.value}}}})
			if e != nil {
				t.Fatal(e)
			}
			html := b.String()
			if strings.Contains(html, "%!") || strings.Contains(html, "0x") {
				t.Fatal("Go pointer or formatting error reached download UI")
			}
			if tc.want != "" && !strings.Contains(html, ">"+tc.want+"</span>") {
				t.Fatalf("expected %s in rendered progress", tc.want)
			}
			if tc.value == nil && strings.Contains(html, "<progress") {
				t.Fatal("unknown progress must not show a numeric bar")
			}
		})
	}
}
