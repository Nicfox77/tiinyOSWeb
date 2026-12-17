package appadmin

import (
	"strings"
	"testing"
)

func TestTheWriterQuotesEveryString(t *testing.T) {
	doc := newComposeMapping()
	doc.set("image", "ghcr.io/open-webui/open-webui:v0.12.2-slim")
	doc.set("restart", "unless-stopped")
	doc.set("mem_limit", int64(2147483648))
	doc.set("cpus", 2.0)
	doc.set("enabled", true)

	text, err := composeYAML(doc)
	if err != nil {
		t.Fatalf("writing: %v", err)
	}
	want := "image: \"ghcr.io/open-webui/open-webui:v0.12.2-slim\"\n" +
		"restart: \"unless-stopped\"\n" +
		"mem_limit: 2147483648\n" +
		"cpus: 2.0\n" +
		"enabled: true\n"
	if text != want {
		t.Errorf("the file is\n%q\nwant\n%q", text, want)
	}
}

func TestTheWriterKeepsTheOrderItWasGiven(t *testing.T) {
	doc := newComposeMapping()
	doc.set("zebra", "z")
	doc.set("alpha", "a")
	doc.set("middle", "m")

	text, err := composeYAML(doc)
	if err != nil {
		t.Fatalf("writing: %v", err)
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("the file holds %d lines, want 3", len(lines))
	}
	if !strings.HasPrefix(lines[0], "zebra") || !strings.HasPrefix(lines[1], "alpha") || !strings.HasPrefix(lines[2], "middle") {
		t.Errorf("the order was not kept:\n%s", text)
	}
}

func TestTheWriterEscapesWhatWouldBreakAScalar(t *testing.T) {
	doc := newComposeMapping()
	doc.set("value", "a \"quoted\" \\ backslash\nnewline\ttab")

	text, err := composeYAML(doc)
	if err != nil {
		t.Fatalf("writing: %v", err)
	}
	if !strings.Contains(text, `\"quoted\"`) {
		t.Errorf("the quotes were not escaped:\n%s", text)
	}
	if !strings.Contains(text, `\\`) {
		t.Errorf("the backslash was not escaped:\n%s", text)
	}
	if !strings.Contains(text, `\n`) || !strings.Contains(text, `\t`) {
		t.Errorf("the control characters were not escaped:\n%s", text)
	}
}

func TestTheReaderReadsBackWhatTheWriterWrote(t *testing.T) {
	doc := newComposeMapping()
	service := newComposeMapping()
	service.set("image", "tailscale/tailscale:latest")
	service.set("container_name", "wa-tailscale")
	service.set("mem_limit", int64(1073741824))
	service.set("cpus", 1.0)
	service.set("cap_add", []string{"NET_ADMIN", "SYS_ADMIN"})
	environment := newComposeMapping()
	environment.set("TS_AUTHKEY", "tskey-auth-0123456789")
	service.set("environment", environment)
	services := newComposeMapping()
	services.set("tailscale", service)
	doc.set("version", "3.8")
	doc.set("services", services)

	text, err := composeYAML(doc)
	if err != nil {
		t.Fatalf("writing: %v", err)
	}
	parsed, err := parseComposeYAML(text)
	if err != nil {
		t.Fatalf("reading: %v", err)
	}
	if !composeEqual(doc, parsed) {
		t.Error("the file did not read back as it was written")
	}
}

func TestTheReaderRefusesATab(t *testing.T) {
	_, err := parseComposeYAML("services:\n\topen-webui:\n\t\timage: \"x\"\n")
	if err == nil {
		t.Fatal("a tab must be refused")
	}
	if !strings.Contains(err.Error(), "tab") {
		t.Errorf("the error %q must name the tab", err.Error())
	}
}

func TestTheReaderRefusesADuplicateKey(t *testing.T) {
	_, err := parseComposeYAML("image: \"a\"\nimage: \"b\"\n")
	if err == nil {
		t.Fatal("a duplicate key must be refused")
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("the error %q must name the duplicate", err.Error())
	}
}

func TestTheReaderRefusesAnUnexpectedIndentation(t *testing.T) {
	_, err := parseComposeYAML("services:\n  open-webui:\n      image: \"x\"\n    other: \"y\"\n")
	if err == nil {
		t.Fatal("an unexpected indentation must be refused")
	}
}

func TestTheReaderRefusesAnUnterminatedQuote(t *testing.T) {
	_, err := parseComposeYAML("image: \"unterminated\n")
	if err == nil {
		t.Fatal("an unterminated quote must be refused")
	}
}

func TestTheReaderRefusesALineThatIsNotAMappingEntry(t *testing.T) {
	_, err := parseComposeYAML("this is not a mapping\n")
	if err == nil {
		t.Fatal("a line that is not a mapping entry must be refused")
	}
}

func TestTheReaderRefusesAnEmptyFile(t *testing.T) {
	_, err := parseComposeYAML("\n# only a comment\n")
	if err == nil {
		t.Fatal("an empty file must be refused")
	}
}

func TestTheValidatorNeedsAServicesSection(t *testing.T) {
	doc := newComposeMapping()
	doc.set("version", "3.8")
	if _, err := validateCompose(doc); err == nil {
		t.Fatal("a compose file without services must be refused")
	}
}

func TestTheValidatorNeedsAtLeastOneService(t *testing.T) {
	doc := newComposeMapping()
	services := newComposeMapping()
	doc.set("services", services)
	if _, err := validateCompose(doc); err == nil {
		t.Fatal("a compose file with no services must be refused")
	}
}

func TestTheValidatorNeedsAnImage(t *testing.T) {
	doc := newComposeMapping()
	service := newComposeMapping()
	service.set("container_name", "wa-open-webui")
	services := newComposeMapping()
	services.set("open-webui", service)
	doc.set("services", services)

	if _, err := validateCompose(doc); err == nil {
		t.Fatal("a service without an image must be refused")
	}
}

func TestTheValidatorAcceptsAValidFile(t *testing.T) {
	doc := newComposeMapping()
	service := newComposeMapping()
	service.set("image", "tailscale/tailscale:latest")
	services := newComposeMapping()
	services.set("tailscale", service)
	doc.set("services", services)

	if _, err := validateCompose(doc); err != nil {
		t.Fatalf("a valid file must be accepted: %v", err)
	}
}

func TestTheComparisonTreatsAnIntegerAndAFloatAsTheSameLimit(t *testing.T) {
	left := map[string]any{"cpus": int64(2)}
	right := map[string]any{"cpus": 2.0}
	if composeEqual(left, right) {
		t.Error("a plain map is not a compose structure")
	}
	if !composeEqualNumber(2, int64(2)) {
		t.Error("the number 2 and the number 2 must be the same limit")
	}
	if !composeEqualNumber(2.5, 2.5) {
		t.Error("a float must equal itself")
	}
	if composeEqualNumber(2.5, int64(2)) {
		t.Error("different numbers must not be equal")
	}
}
