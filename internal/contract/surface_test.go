package contract

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	dtRE    = regexp.MustCompile(`(?is)<dt[^>]*>(.*?)</dt>`)
	ddRE    = regexp.MustCompile(`(?is)<dd[^>]*>(.*?)</dd>`)
	tagRE   = regexp.MustCompile(`(?s)<[^>]+>`)
	spaces  = regexp.MustCompile(`\s+`)
	cmdName = regexp.MustCompile(`^[A-Z][A-Z0-9.]*$`)
)

// TestDocsSurface keeps the hosted reference and the README pointed at the one
// declaration of the command surface. It reads the built markup, so a command
// that reaches the server without reaching the page fails here.
func TestDocsSurface(t *testing.T) {
	page, err := os.ReadFile(filepath.Join("..", "..", "website", "docs", "index.html"))
	if err != nil {
		t.Fatalf("reading the docs surface: %v", err)
	}
	entries := hostedEntries(hostedSection(string(page), "commands"))

	declared := make(map[string]bool, len(Docs))
	for _, d := range Docs {
		declared[d.Name] = true
	}
	for _, d := range Docs {
		text, ok := entries[d.Name]
		if !ok {
			t.Errorf("website/docs/index.html does not document %s", d.Name)
			continue
		}
		for _, keyword := range d.Keywords {
			if !containsWord(text, keyword) {
				t.Errorf("website/docs/index.html does not name %s in the %s entry", keyword, d.Name)
			}
		}
	}
	for name := range entries {
		if !declared[name] {
			t.Errorf("website/docs/index.html documents %s, which the contract does not declare", name)
		}
	}

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("reading README.md: %v", err)
	}
	if !strings.Contains(string(readme), "](docs/commands.md)") {
		t.Error("README.md does not link docs/commands.md, the reference that carries the command inventory")
	}
}

// hostedSection returns the body of the <section id="id"> block, so the
// command checks do not read the install or model-option term lists.
func hostedSection(page, id string) string {
	open := regexp.MustCompile(`(?is)<section[^>]*\bid="` + regexp.QuoteMeta(id) + `"[^>]*>`)
	loc := open.FindStringIndex(page)
	if loc == nil {
		return ""
	}
	rest := page[loc[1]:]
	if end := regexp.MustCompile(`(?is)<section[^>]*>`).FindStringIndex(rest); end != nil {
		return rest[:end[0]]
	}
	return rest
}

// hostedEntries maps each command-shaped <dt> in the page to the text of the
// entry it opens (the term plus its definition). A command declared as one
// entry but presented as several rows (EMB.SCRIPT) accumulates every row.
func hostedEntries(page string) map[string]string {
	entries := map[string]string{}
	for _, loc := range dtRE.FindAllStringSubmatchIndex(page, -1) {
		term := plainText(page[loc[2]:loc[3]])
		name := strings.Fields(term)[0]
		if !cmdName.MatchString(name) {
			continue
		}
		text := term
		if dd := ddRE.FindStringSubmatch(page[loc[1]:]); dd != nil {
			text += " " + plainText(dd[1])
		}
		entries[name] = strings.TrimSpace(entries[name] + " " + text)
	}
	return entries
}

func plainText(fragment string) string {
	return strings.TrimSpace(spaces.ReplaceAllString(html.UnescapeString(tagRE.ReplaceAllString(fragment, " ")), " "))
}

// containsWord reports whether word appears in text as a standalone token, so
// "SET" does not match "SETINFO" and "image" does not match "image_preload".
func containsWord(text, word string) bool {
	re := regexp.MustCompile(`(^|[^A-Za-z0-9_])` + regexp.QuoteMeta(word) + `([^A-Za-z0-9_]|$)`)
	return re.MatchString(text)
}
