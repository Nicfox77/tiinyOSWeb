package appadmin

import (
	"fmt"
	"strconv"
	"strings"
)

// The compose files this package builds are a small, fixed subset of YAML:
// mappings of scalars, mappings of mappings, and lists of scalars. This file
// writes that subset and reads it back.
//
// Two properties matter here.
//
// The writer is deterministic and quotes every string, so the file it produces
// is byte for byte the same for the same input, and a reader never has to
// guess whether a value is a string or something else.
//
// The reader is strict and independent of the writer. A file is only handed to
// the device after it has been read back by this reader and compared with
// what was meant, so a bug in the writer cannot turn into a malformed compose
// file on the device.

// composeMapping is an ordered mapping.
//
// The order is part of the file: the device stores the compose record as it
// was written, and a stable order keeps that record readable and diffable.
type composeMapping struct {
	keys   []string
	values map[string]any
}

// newComposeMapping returns an empty mapping.
func newComposeMapping() *composeMapping {
	return &composeMapping{values: map[string]any{}}
}

// set adds or replaces a key.
func (m *composeMapping) set(key string, value any) {
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
}

// get returns a key's value.
func (m *composeMapping) get(key string) (any, bool) {
	value, ok := m.values[key]
	return value, ok
}

// composeYAML writes a mapping as block style YAML.
//
// The supported value types are string, int64, float64, bool, *composeMapping
// and []string. Anything else is refused rather than written as something the
// reader would not read back the same way.
func composeYAML(doc *composeMapping) (string, error) {
	var b strings.Builder
	if err := writeMapping(&b, doc, 0); err != nil {
		return "", err
	}
	return b.String(), nil
}

// writeMapping writes one mapping at the given indentation.
func writeMapping(b *strings.Builder, m *composeMapping, indent int) error {
	pad := strings.Repeat("  ", indent)
	for _, key := range m.keys {
		value := m.values[key]
		switch typed := value.(type) {
		case *composeMapping:
			if typed == nil {
				return fmt.Errorf("the compose key %q has no value", key)
			}
			fmt.Fprintf(b, "%s%s:\n", pad, key)
			if err := writeMapping(b, typed, indent+1); err != nil {
				return err
			}
		case []string:
			if len(typed) == 0 {
				// An empty list has no readable form in this subset, and a
				// key with nothing under it reads back as null rather than
				// as an empty list.
				return fmt.Errorf("the compose key %q has an empty list", key)
			}
			fmt.Fprintf(b, "%s%s:\n", pad, key)
			for _, item := range typed {
				text, err := composeScalar(item)
				if err != nil {
					return fmt.Errorf("the compose key %q: %w", key, err)
				}
				fmt.Fprintf(b, "%s  - %s\n", pad, text)
			}
		case string, int64, float64, bool:
			text, err := composeScalar(value)
			if err != nil {
				return fmt.Errorf("the compose key %q: %w", key, err)
			}
			fmt.Fprintf(b, "%s%s: %s\n", pad, key, text)
		default:
			return fmt.Errorf("the compose key %q has an unsupported value type %T", key, value)
		}
	}
	return nil
}

// composeScalar writes one scalar.
//
// Strings are always quoted, with the three characters that can break a
// double quoted YAML scalar escaped. Numbers and booleans are written in
// their plain form, which is what the device's own compose files use.
func composeScalar(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return quoteYAML(typed), nil
	case int64:
		return strconv.FormatInt(typed, 10), nil
	case float64:
		text := strconv.FormatFloat(typed, 'f', -1, 64)
		// Keep the decimal point, so a limit of two CPUs reads as "2.0" and
		// not as the integer 2.
		if !strings.ContainsAny(text, ".eE") {
			text += ".0"
		}
		return text, nil
	case bool:
		if typed {
			return "true", nil
		}
		return "false", nil
	default:
		return "", fmt.Errorf("a compose value must be text, a number or a boolean, not %T", value)
	}
}

// quoteYAML writes a string as a double quoted YAML scalar.
func quoteYAML(text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range text {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// yamlLine is one significant line of a compose file.
type yamlLine struct {
	// indent is the number of leading spaces.
	indent int
	// text is the line with its indentation removed.
	text string
	// number is the line number in the file, for error messages.
	number int
}

// parseComposeYAML reads a compose file back.
//
// The reader is strict on purpose. A tab in the indentation, a duplicate
// key, a line that is neither a mapping entry nor a sequence item, and an
// unexpected indentation are all errors rather than something to guess about.
func parseComposeYAML(text string) (*composeMapping, error) {
	lines, err := yamlLines(text)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("the compose file is empty")
	}
	value, next, err := parseBlock(lines, 0, lines[0].indent)
	if err != nil {
		return nil, err
	}
	if next != len(lines) {
		return nil, fmt.Errorf("line %d: unexpected indentation", lines[next].number)
	}
	mapping, ok := value.(*composeMapping)
	if !ok {
		return nil, fmt.Errorf("the compose file is not a mapping")
	}
	return mapping, nil
}

// yamlLines turns a document into its significant lines.
func yamlLines(text string) ([]yamlLine, error) {
	var out []yamlLine
	for number, raw := range strings.Split(text, "\n") {
		if strings.Contains(raw, "\t") {
			return nil, fmt.Errorf("line %d: a tab cannot be used for indentation", number+1)
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		out = append(out, yamlLine{indent: indent, text: trimmed, number: number + 1})
	}
	return out, nil
}

// parseBlock reads one block, which is a mapping or a sequence.
func parseBlock(lines []yamlLine, index, indent int) (any, int, error) {
	if strings.HasPrefix(lines[index].text, "- ") || lines[index].text == "-" {
		return parseSequence(lines, index, indent)
	}
	return parseMapping(lines, index, indent)
}

// parseMapping reads a mapping at one indentation.
func parseMapping(lines []yamlLine, index, indent int) (any, int, error) {
	result := newComposeMapping()
	for index < len(lines) && lines[index].indent == indent {
		line := lines[index]
		if strings.HasPrefix(line.text, "- ") {
			return nil, index, fmt.Errorf("line %d: a sequence cannot sit inside a mapping", line.number)
		}
		key, rest, ok := splitMappingEntry(line.text)
		if !ok {
			return nil, index, fmt.Errorf("line %d: expected \"key: value\"", line.number)
		}
		if _, exists := result.get(key); exists {
			return nil, index, fmt.Errorf("line %d: duplicate key %q", line.number, key)
		}
		index++
		switch {
		case rest != "":
			value, err := parseScalar(rest)
			if err != nil {
				return nil, index, fmt.Errorf("line %d: %w", line.number, err)
			}
			result.set(key, value)
		case index < len(lines) && lines[index].indent > indent:
			value, next, err := parseBlock(lines, index, lines[index].indent)
			if err != nil {
				return nil, next, err
			}
			result.set(key, value)
			index = next
		default:
			result.set(key, nil)
		}
	}
	return result, index, nil
}

// parseSequence reads a sequence of scalars at one indentation.
func parseSequence(lines []yamlLine, index, indent int) (any, int, error) {
	items := []string{}
	for index < len(lines) && lines[index].indent == indent && strings.HasPrefix(lines[index].text, "- ") {
		line := lines[index]
		item := strings.TrimSpace(strings.TrimPrefix(line.text, "-"))
		index++
		if item == "" {
			return nil, index, fmt.Errorf("line %d: a nested block inside a sequence is not supported", line.number)
		}
		value, err := parseScalar(item)
		if err != nil {
			return nil, index, fmt.Errorf("line %d: %w", line.number, err)
		}
		text, ok := value.(string)
		if !ok {
			return nil, index, fmt.Errorf("line %d: a sequence item must be text", line.number)
		}
		items = append(items, text)
	}
	return items, index, nil
}

// splitMappingEntry splits "key: value" into its two halves.
//
// The key is everything before the first colon, trimmed. A colon inside a
// quoted key is not a thing this subset has, so the first colon always ends
// the key.
func splitMappingEntry(text string) (string, string, bool) {
	index := strings.Index(text, ":")
	if index < 0 {
		return "", "", false
	}
	key := strings.TrimSpace(text[:index])
	if key == "" {
		return "", "", false
	}
	rest := strings.TrimSpace(text[index+1:])
	if rest == "" {
		return key, "", true
	}
	return key, rest, true
}

// parseScalar reads one scalar, quoted or plain.
func parseScalar(text string) (any, error) {
	if text == "" {
		return nil, nil
	}
	if strings.HasPrefix(text, `"`) {
		return unquoteYAML(text)
	}
	switch text {
	case "null", "~":
		return nil, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	if number, err := strconv.ParseInt(text, 10, 64); err == nil {
		return number, nil
	}
	if number, err := strconv.ParseFloat(text, 64); err == nil {
		return number, nil
	}
	return text, nil
}

// unquoteYAML reads a double quoted scalar.
func unquoteYAML(text string) (string, error) {
	if len(text) < 2 || !strings.HasSuffix(text, `"`) {
		return "", fmt.Errorf("an unterminated quoted value")
	}
	body := text[1 : len(text)-1]
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(body) {
			return "", fmt.Errorf("an unterminated escape sequence")
		}
		switch body[i] {
		case '\\':
			b.WriteByte('\\')
		case '"':
			b.WriteByte('"')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		default:
			return "", fmt.Errorf("an unsupported escape sequence \\%c", body[i])
		}
	}
	return b.String(), nil
}

// validateCompose checks a compose file and returns what it holds.
//
// The rules are the device's own: a compose file needs a services section,
// it needs at least one service, and every service needs an image.
func validateCompose(doc *composeMapping) (*composeMapping, error) {
	value, ok := doc.get("services")
	if !ok {
		return nil, fmt.Errorf("a compose file needs a services section")
	}
	services, ok := value.(*composeMapping)
	if !ok || len(services.keys) == 0 {
		return nil, fmt.Errorf("a compose file needs at least one service")
	}
	for _, name := range services.keys {
		spec, ok := services.get(name)
		if !ok {
			continue
		}
		service, ok := spec.(*composeMapping)
		if !ok {
			return nil, fmt.Errorf("the service %q has no specification", name)
		}
		image, ok := service.get("image")
		if !ok {
			return nil, fmt.Errorf("the service %q needs an image", name)
		}
		text, ok := image.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("the service %q needs an image", name)
		}
	}
	return doc, nil
}

// composeEqual compares two compose structures.
//
// Numbers are compared as numbers, so a limit written as the integer 2 and
// read back as the float 2.0 are the same limit.
func composeEqual(left, right any) bool {
	switch typed := left.(type) {
	case nil:
		return right == nil
	case string:
		other, ok := right.(string)
		return ok && typed == other
	case bool:
		other, ok := right.(bool)
		return ok && typed == other
	case int64:
		return composeEqualNumber(float64(typed), right)
	case float64:
		return composeEqualNumber(typed, right)
	case []string:
		other, ok := right.([]string)
		if !ok || len(typed) != len(other) {
			return false
		}
		for i := range typed {
			if typed[i] != other[i] {
				return false
			}
		}
		return true
	case *composeMapping:
		other, ok := right.(*composeMapping)
		if !ok || len(typed.keys) != len(other.keys) {
			return false
		}
		for _, key := range typed.keys {
			mine, _ := typed.get(key)
			theirs, ok := other.get(key)
			if !ok || !composeEqual(mine, theirs) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// composeEqualNumber compares two numbers, whatever kind they were written
// as.
func composeEqualNumber(left float64, right any) bool {
	switch typed := right.(type) {
	case int64:
		return left == float64(typed)
	case float64:
		return left == typed
	default:
		return false
	}
}
