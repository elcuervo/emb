package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestConfigurationDocsListEveryKey keeps the reference table honest: every
// YAML key the parser accepts must appear in the configuration docs, so a new
// option cannot ship undocumented.
func TestConfigurationDocsListEveryKey(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "configuration.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	docs := string(data)
	for _, key := range configYAMLKeys(reflect.TypeOf(Config{})) {
		if !strings.Contains(docs, "`"+key+"`") && !strings.Contains(docs, key+":") {
			t.Errorf("docs/configuration.md does not document %q", key)
		}
	}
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
