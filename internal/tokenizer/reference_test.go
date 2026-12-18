package tokenizer

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func refTokenizer(t *testing.T) *RefTokenizer {
	t.Helper()
	tok, err := NewTokenizer("../../models/minilm/tokenizer.json", false)
	if err != nil {
		t.Skipf("test tokenizer not present: %v (run: just download-model)", err)
	}
	return tok
}

func TestEncodePadOutputUsesLegacyAllOneMask(t *testing.T) {
	tok, err := NewTokenizer("../../testdata/laya/tokenizer/tokenizer.json", true)
	if err != nil {
		t.Fatalf("loading test tokenizer: %v", err)
	}
	defer tok.Close()
	ids, mask, err := tok.Encode("hello", 16)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 16 || len(mask) != 16 {
		t.Fatalf("padded lengths = %d/%d, want 16/16", len(ids), len(mask))
	}
	for i, v := range mask {
		if v != 1 {
			t.Fatalf("legacy attention mask[%d] = %d, want 1", i, v)
		}
	}
}

// assertWordIDs checks every subword maps to a word index in range, word
// indices never go backwards, and the given (start, end) sub-ranges map to the
// expected word indices.
func assertWordIDs(t *testing.T, wordIDs []int64, checks map[int]int64) {
	t.Helper()
	for i, w := range wordIDs {
		if w < 0 {
			t.Fatalf("subword %d has no word (got %d)", i, w)
		}
	}
	for i := 1; i < len(wordIDs); i++ {
		if wordIDs[i] < wordIDs[i-1] {
			t.Fatalf("wordIDs not monotonic at %d: %d -> %d", i, wordIDs[i-1], wordIDs[i])
		}
	}
	for idx, want := range checks {
		if idx >= len(wordIDs) || wordIDs[idx] != want {
			t.Fatalf("subword %d: want word %d, got %d (all: %v)", idx, want, wordIDs[idx], wordIDs)
		}
	}
}

func TestEncodePretokenizedBasicWords(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()

	ids, wordIDs, err := tok.EncodePretokenized([]string{"hello", "world"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || len(wordIDs) != 2 {
		t.Fatalf("expected 2 subwords for hello/world, got ids=%d wordIDs=%d", len(ids), len(wordIDs))
	}
	assertWordIDs(t, wordIDs, map[int]int64{0: 0, 1: 1})
}

func TestEncodePretokenizedMultiSubword(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()

	// "tokenization" splits into ["token", "##ization"]; both subwords belong
	// to word 0, and a following word must map to 1.
	ids, wordIDs, err := tok.EncodePretokenized([]string{"tokenization", "world"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) < 3 {
		t.Fatalf("expected >=3 subwords, got %d", len(ids))
	}
	// Find the transition: all before index 1+len(first word's subwords) are word 0.
	assertWordIDs(t, wordIDs, map[int]int64{0: 0, len(ids) - 1: 1})
}

func TestEncodePretokenizedMultibyte(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()

	// café and naïve contain multi-byte runes: if the tokenizer's offsets were
	// byte-based (rather than rune-based), attribution would drift and this
	// test fails at the last word.
	ids, wordIDs, err := tok.EncodePretokenized([]string{"café", "naïve", "wörld"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) == 0 {
		t.Fatal("no subwords produced")
	}
	assertWordIDs(t, wordIDs, map[int]int64{len(ids) - 1: 2})
}

func TestEncodePretokenizedTruncation(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()

	full, _, err := tok.EncodePretokenized([]string{"apple", "banana", "cherry", "date"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	const maxLen = 4
	ids, wordIDs, err := tok.EncodePretokenized([]string{"apple", "banana", "cherry", "date"}, maxLen)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != maxLen {
		t.Fatalf("expected %d subwords after truncation, got %d", maxLen, len(ids))
	}
	if len(wordIDs) != maxLen {
		t.Fatalf("wordIDs must truncate with ids: len=%d", len(wordIDs))
	}
	for i := 0; i < maxLen; i++ {
		if ids[i] != full[i] {
			t.Fatalf("truncated ids mismatch at %d", i)
		}
	}
	assertWordIDs(t, wordIDs, nil)
}

func TestEncodePretokenizedNoSpecialTokens(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()

	// Words that naturally split into subwords must keep per-word alignment
	// end-to-end with no hidden special tokens injected (add_special_tokens
	// is disabled, so no [CLS]/[SEP] anywhere in the ids).
	words := []string{"apple", "banana", "cherry", "date", "elderberry"}
	ids, wordIDs, err := tok.EncodePretokenized(words, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) == 0 {
		t.Fatal("no subwords produced")
	}
	assertWordIDs(t, wordIDs, map[int]int64{0: 0, len(ids) - 1: int64(len(words) - 1)})
	// All five words must be represented.
	seen := map[int64]bool{}
	for _, w := range wordIDs {
		seen[w] = true
	}
	for i := range words {
		if !seen[int64(i)] {
			t.Fatalf("word %d never appears in wordIDs %v", i, wordIDs)
		}
	}
}

// layaTokenizer loads the vendored tiny Laya tokenizer (committed under
// testdata, so no model download is required).
func layaTokenizer(t *testing.T) *RefTokenizer {
	t.Helper()
	tok, err := NewTokenizer("../../testdata/laya/tokenizer/tokenizer.json", false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tok.Close() })
	return tok
}

// TestSpecialTokenIDsResolvedFromAddedTokens verifies the mask/cls/sep/pad ids
// resolve from the tokenizer's added_tokens (0/2/3/4 for the Laya fixture)
// and that the mask token's text is reported for sequence construction.
func TestSpecialTokenIDsResolvedFromAddedTokens(t *testing.T) {
	tok := layaTokenizer(t)
	ids, err := tok.SpecialTokenIDs()
	if err != nil {
		t.Fatal(err)
	}
	if ids.Mask != 4 || ids.CLS != 2 || ids.SEP != 3 || ids.PAD != 0 {
		t.Fatalf("special ids = %+v, want mask=4 cls=2 sep=3 pad=0", ids)
	}
	if ids.MaskToken != "[MASK]" {
		t.Fatalf("mask token = %q, want [MASK]", ids.MaskToken)
	}
}

// TestEncodePlainMatchesReference verifies EncodePlain equals the tokenizers
// `encode(text, add_special_tokens=False)` output for the tiny WordLevel
// tokenizer (exact ids from the vendored corpus embed block).
func TestEncodePlainMatchesReference(t *testing.T) {
	tok := layaTokenizer(t)
	texts := []struct {
		in   string
		want []int64
	}{
		{"hello world refund charged twice please invoice ", []int64{5, 6, 7, 8, 9, 10, 11}},
		{"refund me", []int64{7, 70}},
		{"", nil},
	}
	for _, tt := range texts {
		got, err := tok.EncodePlain(tt.in, 0)
		if err != nil {
			t.Fatal(err)
		}
		if !slicesEqual(got, tt.want) {
			t.Fatalf("EncodePlain(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
	// maxLength truncation is front-truncation, like the other plain encoders.
	got, err := tok.EncodePlain("hello world refund", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != 5 || got[1] != 6 {
		t.Fatalf("EncodePlain truncated = %v, want [5 6]", got)
	}
}

// TestAddedTokensByContentToleratesUnreadableInput pins the helper's two
// fallthrough paths: a missing file and malformed JSON each yield an empty map,
// so a tokenizer whose file has no added_tokens still loads.
func TestAddedTokensByContentToleratesUnreadableInput(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "tokenizer.json")
	if err := os.WriteFile(good, []byte(`{"added_tokens":[{"content":"[PAD]","id":0},{"content":"[MASK]","id":4}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got := addedTokensByContent(good)
	if len(got) != 2 || got["[PAD]"] != 0 || got["[MASK]"] != 4 {
		t.Fatalf("addedTokensByContent = %v", got)
	}
	if got := addedTokensByContent(filepath.Join(dir, "absent.json")); len(got) != 0 {
		t.Fatalf("missing file = %v, want empty", got)
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := addedTokensByContent(bad); len(got) != 0 {
		t.Fatalf("malformed file = %v, want empty", got)
	}
}

// TestSpecialNamesReadsBothConfigForms pins the sibling-file discovery: the
// string form, the {"content": ...} hash form, the later file winning, missing
// keys, and malformed files being skipped rather than fatal.
func TestSpecialNamesReadsBothConfigForms(t *testing.T) {
	dir := t.TempDir()
	if names := specialNames(dir, "mask"); names != nil {
		t.Fatalf("no config files = %v, want nil", names)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("special_tokens_map.json", `{"mask_token":"<mask>","sep_token":"</s>"}`)
	if names := specialNames(dir, "mask"); !reflect.DeepEqual(names, []string{"<mask>"}) {
		t.Fatalf("string form = %v", names)
	}
	// The later file wins, and the hash form's "content" is what counts.
	write("tokenizer_config.json", `{"mask_token":{"content":"[MASK]"}}`)
	if names := specialNames(dir, "mask"); !reflect.DeepEqual(names, []string{"[MASK]"}) {
		t.Fatalf("hash form = %v", names)
	}
	// A key present only in the earlier file still resolves.
	if names := specialNames(dir, "sep"); !reflect.DeepEqual(names, []string{"</s>"}) {
		t.Fatalf("earlier-file key = %v", names)
	}
	// A key in neither file is nil, not an error.
	write("special_tokens_map.json", `{"unk_token":"[UNK]"}`)
	if names := specialNames(dir, "pad"); names != nil {
		t.Fatalf("absent key = %v, want nil", names)
	}
	// A malformed later file is skipped, not fatal.
	write("tokenizer_config.json", `{bad json`)
	if names := specialNames(dir, "mask"); names != nil {
		t.Fatalf("malformed config = %v, want nil", names)
	}
}

func slicesEqual(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
