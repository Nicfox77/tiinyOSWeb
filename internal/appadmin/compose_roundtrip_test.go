package appadmin

import (
	"strings"
	"testing"
)

// The writer and the reader have to agree about every value the catalog can
// produce, including the awkward ones.
func TestTheWriterAndTheReaderAgreeAboutAwkwardValues(t *testing.T) {
	values := []string{
		"",
		"a value with spaces",
		"a value with a colon: inside",
		"a value with \"quotes\"",
		"a value with a \\ backslash",
		"a value with a\nnewline",
		"a value with a\ttab",
		"a value with a # hash",
		"a value that looks like a number: 42",
		"a value that looks like a boolean: true",
		"a value that looks like null: null",
		"a value with unicode: café",
		"a value with a yaml marker: ---",
		"a value with a percent sign: 100%",
		"a value that is only spaces:   ",
	}
	for _, value := range values {
		doc := newComposeMapping()
		doc.set("value", value)

		text, err := composeYAML(doc)
		if err != nil {
			t.Errorf("the value %q could not be written: %v", value, err)
			continue
		}
		parsed, err := parseComposeYAML(text)
		if err != nil {
			t.Errorf("the value %q did not read back: %v", value, err)
			continue
		}
		got, ok := parsed.get("value")
		if !ok {
			t.Errorf("the value %q was lost", value)
			continue
		}
		text, ok = got.(string)
		if !ok {
			t.Errorf("the value %q came back as %T, want a string", value, got)
			continue
		}
		if text != value {
			t.Errorf("the value %q came back as %q", value, text)
		}
	}
}

func TestTheWriterAndTheReaderAgreeAboutAwkwardLists(t *testing.T) {
	lists := [][]string{
		{"one"},
		{"one", "two"},
		{""},
		{"a value with a colon: inside"},
		{"a value with \"quotes\""},
		{"a value with a\nnewline"},
	}
	for _, list := range lists {
		doc := newComposeMapping()
		doc.set("items", list)

		text, err := composeYAML(doc)
		if err != nil {
			t.Errorf("the list %v could not be written: %v", list, err)
			continue
		}
		parsed, err := parseComposeYAML(text)
		if err != nil {
			t.Errorf("the list %v did not read back: %v", list, err)
			continue
		}
		got, ok := parsed.get("items")
		if !ok {
			t.Errorf("the list %v was lost", list)
			continue
		}
		items, ok := got.([]string)
		if !ok {
			t.Errorf("the list %v came back as %T, want a list", list, got)
			continue
		}
		if len(items) != len(list) {
			t.Errorf("the list %v came back as %v", list, items)
			continue
		}
		for i := range list {
			if items[i] != list[i] {
				t.Errorf("the list %v came back as %v", list, items)
				break
			}
		}
	}
}

func TestTheWriterRefusesAnEmptyList(t *testing.T) {
	doc := newComposeMapping()
	doc.set("items", []string{})
	if _, err := composeYAML(doc); err == nil {
		t.Fatal("an empty list must be refused")
	}
}

func TestTheWriterRefusesAValueTypeItCannotWrite(t *testing.T) {
	doc := newComposeMapping()
	doc.set("value", map[string]string{"not": "supported"})
	if _, err := composeYAML(doc); err == nil {
		t.Fatal("an unsupported value type must be refused")
	}
}

func TestTheReaderRefusesANestedBlockInASequence(t *testing.T) {
	// A sequence item with a block under it has no readable form in this
	// subset.
	_, err := parseComposeYAML("items:\n  -\n    name: \"x\"\n")
	if err == nil {
		t.Fatal("a nested block inside a sequence must be refused")
	}
}

func TestTheReaderReadsASequenceItemWithAColonAsOnePlainItem(t *testing.T) {
	// A colon inside a plain scalar is legal, and the writer never produces
	// such an item, so the reader keeps it as one item rather than refusing
	// a file it did not write.
	doc, err := parseComposeYAML("items:\n  - name: \"x\"\n")
	if err != nil {
		t.Fatalf("reading: %v", err)
	}
	value, ok := doc.get("items")
	if !ok {
		t.Fatal("the items were lost")
	}
	items, ok := value.([]string)
	if !ok {
		t.Fatalf("the items came back as %T, want a list", value)
	}
	if len(items) != 1 || items[0] != "name: \"x\"" {
		t.Errorf("the items came back as %v", items)
	}
}

func TestTheReaderRefusesASequenceItemThatIsNotText(t *testing.T) {
	_, err := parseComposeYAML("items:\n  - 42\n")
	if err == nil {
		t.Fatal("a sequence item that is not text must be refused")
	}
}

func TestTheReaderAcceptsCommentsAndBlankLines(t *testing.T) {
	doc, err := parseComposeYAML("# a comment\n\nimage: \"tailscale/tailscale:latest\"\n\n")
	if err != nil {
		t.Fatalf("reading: %v", err)
	}
	value, ok := doc.get("image")
	if !ok {
		t.Fatal("the image was lost")
	}
	if value != "tailscale/tailscale:latest" {
		t.Errorf("the image is %v", value)
	}
}

func TestTheReaderRefusesAnUnsupportedEscape(t *testing.T) {
	_, err := parseComposeYAML("value: \"a \\q escape\"\n")
	if err == nil {
		t.Fatal("an unsupported escape must be refused")
	}
}

func TestTheReaderRefusesAnUnterminatedEscape(t *testing.T) {
	_, err := parseComposeYAML("value: \"a trailing backslash \\\"\n")
	if err == nil {
		t.Fatal("an unterminated escape must be refused")
	}
}

func TestAValueThatLooksLikeAKeyIsStillAValue(t *testing.T) {
	doc := newComposeMapping()
	doc.set("image", "not: a key")
	text, err := composeYAML(doc)
	if err != nil {
		t.Fatalf("writing: %v", err)
	}
	if !strings.Contains(text, "\"not: a key\"") {
		t.Errorf("the value was not quoted:\n%s", text)
	}
	parsed, err := parseComposeYAML(text)
	if err != nil {
		t.Fatalf("reading: %v", err)
	}
	value, _ := parsed.get("image")
	if value != "not: a key" {
		t.Errorf("the value came back as %v", value)
	}
}
