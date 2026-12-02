package config

import (
	"bufio"
	"html"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// referenceTableHeaders are the headers of the reference tables that list
// configuration keys: model options, script entries, and the per-section
// "Setting / CLI flag" tables.
var referenceTableHeaders = map[string]bool{
	"| Field | Default | Description |":                        true,
	"| Field | Description |":                                  true,
	"| Setting / CLI flag | Default | Live update | Meaning |": true,
}

// TestConfigurationDocsListEveryKey keeps the reference tables honest in both
// directions: every YAML key the parser accepts has a row, and every row names
// a key the parser accepts. Prose and the full example do not satisfy the
// check, so a key documented only in a paragraph is reported as missing.
func TestConfigurationDocsListEveryKey(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "configuration.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	documented := configDocTableKeys(string(data))

	accepted := map[string]bool{}
	for _, key := range configYAMLKeys(reflect.TypeOf(Config{})) {
		accepted[key] = true
	}

	var missing, stale []string
	for key := range accepted {
		if !documented[key] {
			missing = append(missing, key)
		}
	}
	for key := range documented {
		if !accepted[key] {
			stale = append(stale, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("docs/configuration.md reference tables do not document %q", missing)
	}
	if len(stale) > 0 {
		t.Errorf("docs/configuration.md reference tables document keys the parser rejects: %q", stale)
	}
}

// configDocTableKeys returns the keys the reference tables list: the first
// column of a reference table, when it is one backticked token optionally
// followed by a backticked CLI flag. A dotted key (`telemetry.endpoint`) is
// compared by its leaf, which is the yaml tag inside the block.
func configDocTableKeys(docs string) map[string]bool {
	keys := map[string]bool{}
	inTable := false
	scanner := bufio.NewScanner(strings.NewReader(docs))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "|") {
			inTable = false
			continue
		}
		if referenceTableHeaders[strings.TrimSpace(line)] {
			inTable = true
			continue
		}
		if !inTable {
			continue
		}
		cell, ok := firstTableCell(line)
		if !ok {
			continue
		}
		key, ok := tableKey(cell)
		if !ok {
			continue
		}
		if i := strings.LastIndexByte(key, '.'); i >= 0 {
			key = key[i+1:]
		}
		keys[key] = true
	}
	return keys
}

// firstTableCell returns the trimmed text of a table row's first cell.
func firstTableCell(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "|")
	if !ok {
		return "", false
	}
	cell, _, found := strings.Cut(rest, "|")
	if !found {
		return "", false
	}
	return strings.TrimSpace(cell), true
}

// tableKey extracts the key a first cell documents: `key` or `key` / `-flag`.
// A cell naming anything else (a default, a preset value) is not a key row.
func tableKey(cell string) (string, bool) {
	token, ok := strings.CutPrefix(cell, "`")
	if !ok {
		return "", false
	}
	key, rest, ok := strings.Cut(token, "`")
	if !ok || !isDocKey(key) {
		return "", false
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return key, true
	}
	rest = strings.TrimPrefix(rest, "/ ")
	flag, ok := strings.CutPrefix(rest, "`-")
	if !ok {
		return "", false
	}
	if _, tail, ok := strings.Cut(flag, "`"); ok && !strings.Contains(tail, "`") {
		return key, true
	}
	return "", false
}

// isDocKey reports whether s looks like a configuration key rather than a
// documented value: lowercase letters, digits, underscores, and dots.
func isDocKey(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// configYAMLKeys walks the config structs (including nested and repeated ones)
// and returns the yaml tag of every exported field.
func configYAMLKeys(t reflect.Type) []string {
	seen := map[reflect.Type]bool{}
	keys := map[string]bool{}
	var walk func(reflect.Type)
	walk = func(t reflect.Type) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice ||
			t.Kind() == reflect.Array || t.Kind() == reflect.Map {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || seen[t] {
			return
		}
		seen[t] = true
		for i := range t.NumField() {
			f := t.Field(i)
			if f.PkgPath != "" {
				continue
			}
			name := strings.Split(f.Tag.Get("yaml"), ",")[0]
			if name != "" && name != "-" {
				keys[name] = true
			}
			walk(f.Type)
		}
	}
	walk(t)
	out := make([]string, 0, len(keys))
	for k := range keys {
		out = append(out, k)
	}
	return out
}

// TestHostedDocsNameEveryConfigKey extends the reference-table check to the
// hosted docs surface: every key the parser accepts must be named there too,
// so the site cannot fall behind the configuration the binary accepts.
func TestHostedDocsNameEveryConfigKey(t *testing.T) {
	path := filepath.Join("..", "..", "website", "docs", "index.html")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	text := hostedPlainText(string(data))

	var missing []string
	for _, key := range topLevelConfigKeys(reflect.TypeOf(Config{})) {
		if !hostedContainsWord(text, key) {
			missing = append(missing, key)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("website/docs/index.html does not name the configuration keys %q", missing)
	}
}

var hostedTagRE = regexp.MustCompile(`(?s)<[^>]+>`)

func hostedPlainText(page string) string {
	return html.UnescapeString(hostedTagRE.ReplaceAllString(page, " "))
}

// hostedContainsWord reports whether key appears as a standalone token, so
// "image" does not match "image_preload".
func hostedContainsWord(text, key string) bool {
	re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(key) + `([^A-Za-z0-9_]|$)`)
	return re.MatchString(text)
}

// topLevelConfigKeys returns the yaml tags of the root Config's own fields.
// Nested model and image-preset fields are reference material for
// docs/configuration.md; the hosted surface is held to the keys a deployment
// sets at the top level.
func topLevelConfigKeys(t reflect.Type) []string {
	out := make([]string, 0, t.NumField())
	for i := range t.NumField() {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		name := strings.Split(f.Tag.Get("yaml"), ",")[0]
		if name != "" && name != "-" {
			out = append(out, name)
		}
	}
	return out
}
