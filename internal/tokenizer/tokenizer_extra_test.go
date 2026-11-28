package tokenizer

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/daulet/tokenizers"
)

func TestNewTokenizerMissingFile(t *testing.T) {
	_, err := NewTokenizer(filepath.Join(t.TempDir(), "absent.json"), false)
	if err == nil || !strings.Contains(err.Error(), "loading tokenizer") {
		t.Fatalf("err = %v, want a loading error", err)
	}
}

func TestEncodePadsAndRejectsImpossibleBudget(t *testing.T) {
	tok, err := NewTokenizer("../../models/minilm/tokenizer.json", true)
	if err != nil {
		t.Skipf("minilm tokenizer not present: %v", err)
	}
	defer tok.Close()

	ids, mask, err := tok.Encode("hello world", 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 8 || len(mask) != 8 {
		t.Fatalf("padded lengths = %d/%d, want 8/8", len(ids), len(mask))
	}
	ones := 0
	for _, m := range mask {
		ones += int(m)
	}
	if ones < 3 || ones == 8 {
		t.Fatalf("mask = %v, want real tokens followed by padding", mask)
	}
	// Two special tokens cannot fit a one-token budget; padding to maxLength
	// would index past the buffer, so the request is rejected.
	if _, _, err := tok.Encode("hello world", 1); err == nil || !strings.Contains(err.Error(), "max_length") {
		t.Fatalf("err = %v, want an impossible-budget error", err)
	}
}

func TestSpecialTokenIDsProbeFallback(t *testing.T) {
	tok := layaTokenizer(t)
	origAdded, origProbe := addedTokensFor, encodeProbe
	defer func() { addedTokensFor, encodeProbe = origAdded, origProbe }()

	addedTokensFor = func(string) map[string]int { return map[string]int{} }
	encodeProbe = func(*tokenizers.Tokenizer, string) []uint32 { return []uint32{7} }

	ids, err := tok.SpecialTokenIDs()
	if err != nil {
		t.Fatal(err)
	}
	if ids.Mask != 7 || ids.CLS != 7 || ids.SEP != 7 || ids.PAD != 7 {
		t.Fatalf("probe ids = %+v, want all 7", ids)
	}
	if ids.MaskToken != "[MASK]" {
		t.Fatalf("mask token = %q, want [MASK]", ids.MaskToken)
	}
}

func TestSpecialTokenIDsDefaultProbe(t *testing.T) {
	tok := layaTokenizer(t)
	orig := addedTokensFor
	defer func() { addedTokensFor = orig }()
	addedTokensFor = func(string) map[string]int { return nil }

	// With no added-token map, the real single-token encode probe finds the
	// fixture's specials in its vocabulary.
	ids, err := tok.SpecialTokenIDs()
	if err != nil {
		t.Fatal(err)
	}
	if ids.Mask != 4 || ids.CLS != 2 || ids.SEP != 3 || ids.PAD != 0 {
		t.Fatalf("probe ids = %+v, want the fixture's mask=4 cls=2 sep=3 pad=0", ids)
	}
}

func TestSpecialTokenIDsErrors(t *testing.T) {
	tok := layaTokenizer(t)
	origAdded, origProbe := addedTokensFor, encodeProbe
	defer func() { addedTokensFor, encodeProbe = origAdded, origProbe }()
	addedTokensFor = func(string) map[string]int { return nil }

	candidates := map[string][]string{
		"mask": {"[MASK]", "<mask>"},
		"cls":  {"[CLS]", "<s>", "<cls>", "<bos>"},
		"sep":  {"[SEP]", "</s>", "<sep>", "<eos>"},
		"pad":  {"[PAD]", "<pad>"},
	}
	for _, tc := range []struct {
		name string
		kind string // "" fails every candidate (the no-token error)
	}{
		{"no token at all", ""},
		{"mask missing", "mask"},
		{"cls missing", "cls"},
		{"sep missing", "sep"},
		{"pad missing", "pad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind, ok := candidates[tc.kind]
			encodeProbe = func(_ *tokenizers.Tokenizer, s string) []uint32 {
				if !ok {
					return []uint32{1, 2}
				}
				for _, c := range kind {
					if s == c {
						return []uint32{1, 2}
					}
				}
				return []uint32{1}
			}
			_, err := tok.SpecialTokenIDs()
			if err == nil {
				t.Fatal("expected an error")
			}
			want := tc.kind
			if want == "" {
				want = "token"
			}
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %v, want it to mention %q", err, want)
			}
		})
	}
}

func TestEncodePretokenizedMismatchedEncoding(t *testing.T) {
	tok := layaTokenizer(t)
	orig := encodePretokenizedRaw
	defer func() { encodePretokenizedRaw = orig }()
	encodePretokenizedRaw = func(*tokenizers.Tokenizer, string) tokenizers.Encoding {
		return tokenizers.Encoding{IDs: []uint32{1}, AttentionMask: []uint32{1}}
	}
	if _, _, err := tok.EncodePretokenized([]string{"a"}, 0); err == nil || !strings.Contains(err.Error(), "ids and") {
		t.Fatalf("err = %v, want an ids/offsets mismatch", err)
	}
}

func TestEncodePretokenizedTruncatesSubword(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()

	// Two words that each split into several subwords, capped at one token.
	ids, wordIDs, err := tok.EncodePretokenized([]string{"tokenization", "tokenization"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || len(wordIDs) != 1 || wordIDs[0] != 0 {
		t.Fatalf("truncated = ids %v, wordIDs %v; want one token of word 0", ids, wordIDs)
	}
}

func TestWordForOffsetNeverMatches(t *testing.T) {
	if got := wordForOffset(10, 11, []int{0}, []int{5}); got != -1 {
		t.Fatalf("wordForOffset = %d, want -1", got)
	}
}

func TestEncodePairOffsetsTrimErrors(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()
	orig := pairTrimByMask
	defer func() { pairTrimByMask = orig }()
	boom := errors.New("boom")

	calls := 0
	pairTrimByMask = func(*tokenizers.Encoding) ([]int64, [][2]int, error) {
		calls++
		if calls == 1 {
			return nil, nil, boom
		}
		return []int64{1}, [][2]int{{0, 0}}, nil
	}
	if _, _, _, _, err := tok.EncodePairOffsets("a", "b", 8); !errors.Is(err, boom) {
		t.Fatalf("first-part err = %v, want boom", err)
	}

	calls = 0
	pairTrimByMask = func(*tokenizers.Encoding) ([]int64, [][2]int, error) {
		calls++
		if calls == 2 {
			return nil, nil, boom
		}
		return []int64{1, 2}, [][2]int{{0, 0}, {1, 1}}, nil
	}
	if _, _, _, _, err := tok.EncodePairOffsets("a", "b", 8); !errors.Is(err, boom) {
		t.Fatalf("second-part err = %v, want boom", err)
	}
}

func TestEncodePairOffsetsEmptyFirstPart(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()
	orig := pairTrimByMask
	defer func() { pairTrimByMask = orig }()
	pairTrimByMask = func(*tokenizers.Encoding) ([]int64, [][2]int, error) { return nil, nil, nil }
	if _, _, _, _, err := tok.EncodePairOffsets("a", "b", 8); err == nil || !strings.Contains(err.Error(), "first part produced no tokens") {
		t.Fatalf("err = %v, want an empty-first-part error", err)
	}
}

func TestEncodePairOffsetsDefaultBudgetAndTinyPrefix(t *testing.T) {
	tok := refTokenizer(t)
	defer tok.Close()

	// maxLength 0 falls back to DefaultMaxLength.
	ids, _, _, sep, err := tok.EncodePairOffsets("a", "b", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) > DefaultMaxLength || sep < 2 {
		t.Fatalf("default budget = %d ids, sep %d", len(ids), sep)
	}

	// A one-token first part leaves no room for the prefix after the budget
	// clamp, so the pair is rejected rather than emitted without a separator.
	orig := pairTrimByMask
	defer func() { pairTrimByMask = orig }()
	calls := 0
	pairTrimByMask = func(*tokenizers.Encoding) ([]int64, [][2]int, error) {
		calls++
		if calls == 1 {
			return []int64{7}, [][2]int{{0, 0}}, nil
		}
		return []int64{1, 2}, [][2]int{{0, 1}, {1, 2}}, nil
	}
	if _, _, _, _, err := tok.EncodePairOffsets("a", "b", 3); err == nil || !strings.Contains(err.Error(), "first part too short") {
		t.Fatalf("err = %v, want a too-short-first-part error", err)
	}
}

func TestTruncatePairPartClamps(t *testing.T) {
	ids, off := truncatePairPart([]int64{1, 2}, [][2]int{{0, 1}, {1, 2}}, 5)
	if len(ids) != 2 || len(off) != 2 {
		t.Fatalf("clamped = %v/%v, want both parts of length 2", ids, off)
	}
}

func TestSlicesFromEncodingErrors(t *testing.T) {
	// The attention mask selects a token the ids/offsets do not carry.
	if _, _, _, err := slicesFromEncoding(&tokenizers.Encoding{AttentionMask: []uint32{1}}, 0); err == nil || !strings.Contains(err.Error(), "non-pad tokens") {
		t.Fatalf("inconsistent err = %v", err)
	}
	// No real tokens at all.
	if _, _, _, err := slicesFromEncoding(&tokenizers.Encoding{}, 0); err == nil || !strings.Contains(err.Error(), "no tokens") {
		t.Fatalf("empty err = %v", err)
	}
}

func TestBertPunctASCIIClasses(t *testing.T) {
	for _, r := range []rune{':', ';', '<', '=', '>', '?', '@', '[', '\\', ']', '^', '_', '`', '{', '|', '}', '~'} {
		if !bertPunct(r) {
			t.Fatalf("bertPunct(%q) = false, want true", r)
		}
	}
}
