package pipeline

import (
	"fmt"
	"testing"
)

// Reuse token buffers so the only allocation is the encoding slice, regardless
// of row count. Include different widths without timing a native tokenizer.
type shapeBenchTok struct{ ids [128]int64 }

func (t *shapeBenchTok) Encode(text string, maxLen int) ([]int64, []int64, error) {
	return t.ids[:min(len(text), maxLen)], nil, nil
}

func (*shapeBenchTok) Close() error { return nil }

func BenchmarkEncodeTextsShape(b *testing.B) {
	for _, rows := range []int{1, 8, 32} {
		b.Run(fmt.Sprintf("rows=%d", rows), func(b *testing.B) {
			tok := &shapeBenchTok{}
			texts := make([]string, rows)
			for i := range texts {
				texts[i] = string(make([]byte, 16+i*8))
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, _, _, err := encodeTexts(tok, texts, 128); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
