package server

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestTextCacheKeyBytes(t *testing.T) {
	for _, text := range []string{"", "a\x00\xffb", strings.Repeat("ab ", 256)} {
		sum := sha256.Sum256([]byte(text))
		want := "txt:team:model:" + hex.EncodeToString(sum[:])
		if got := textCacheKey("team:model", text); got != want {
			t.Fatalf("text key = %q, want %q", got, want)
		}
	}
}

// TestTextCacheKeyNamespaces verifies text embeddings live in their own cache
// namespace. Text, image, and script reply-cache entries share one cache map,
// so an unprefixed "model:text" key could collide with an image entry
// ("img:<model>:<sha256>") for a text literally shaped like one.
func TestTextCacheKeyNamespaces(t *testing.T) {
	data := []byte("some cached image bytes")
	sum := sha256.Sum256(data)
	text := "vision:" + hex.EncodeToString(sum[:])

	textKey := textCacheKey("img", text)
	wantPrefix := "img:vision:" + hex.EncodeToString(sum[:]) + ":"
	if got := imageCacheKeyPrefix("vision", data); got != wantPrefix {
		t.Fatalf("image cache key prefix = %q, want %q", got, wantPrefix)
	}
	imgKey := imageCacheKey("vision", data, "embedding")
	if textKey == imgKey {
		t.Fatalf("text and image cache keys collide: %q", textKey)
	}
	if got := modelOf(textKey); got != "img" {
		t.Fatalf("modelOf(text key) = %q, want img", got)
	}
	if got := modelOf(imgKey); got != "vision" {
		t.Fatalf("modelOf(image key) = %q, want vision", got)
	}
	// Two different texts under the same model stay distinct.
	if textCacheKey("m", "a") == textCacheKey("m", "b") {
		t.Fatal("distinct texts produced the same cache key")
	}
	// Two outputs of one image under one model stay distinct and both attribute
	// to the model.
	pooled := imageCacheKey("vision", data, "embedding")
	grid := imageCacheKey("vision", data, "patches")
	if got := imageCacheKey("vision", data, "embedding"); got != wantPrefix+"embedding" {
		t.Fatalf("image cache key = %q, want unchanged byte identity %q", got, wantPrefix+"embedding")
	}
	if pooled == grid {
		t.Fatal("two outputs of one image share a cache key")
	}
	for _, key := range []string{pooled, grid} {
		if got := modelOf(key); got != "vision" {
			t.Fatalf("modelOf(%q) = %q, want vision", key, got)
		}
	}
}

var imageKeyBenchSink string

func BenchmarkImageCacheKeyHashing(b *testing.B) {
	data := make([]byte, 64<<10)
	outputs := []string{"embedding", "patches", "tokens"}
	b.Run("rehash-per-output", func(b *testing.B) {
		b.SetBytes(int64(len(data) * len(outputs)))
		for b.Loop() {
			for _, output := range outputs {
				imageKeyBenchSink = imageCacheKey("vision", data, output)
			}
		}
	})
	b.Run("hash-once", func(b *testing.B) {
		b.SetBytes(int64(len(data)))
		for b.Loop() {
			prefix := imageCacheKeyPrefix("vision", data)
			for _, output := range outputs {
				imageKeyBenchSink = prefix + output
			}
		}
	})
}

// TestModelOfHandlesColonsInModelNames verifies per-model attribution when a
// model name itself contains a colon. The keys are parsed positionally (a
// fixed-width digest suffix), not up to the first colon, so such models keep
// their own stats bucket and FlushModel scope.
func TestModelOfHandlesColonsInModelNames(t *testing.T) {
	const model = "team:model"
	cases := map[string]string{
		textCacheKey(model, "some text"):                                                                       "txt key",
		imageCacheKey(model, []byte("image bytes"), "patches"):                                                 "img key",
		model + ":" + strings.Repeat("a", sha1HexLen) + ":" + strings.Repeat("b", sha256HexLen) + ":some text": "script key",
	}
	for key, kind := range cases {
		if got := modelOf(key); got != model {
			t.Errorf("modelOf(%s key) = %q, want %q", kind, got, model)
		}
	}
	// Legacy unprefixed keys without a digest suffix still attribute to the
	// first colon.
	if got := modelOf("plain:entry"); got != "plain" {
		t.Errorf("modelOf(legacy key) = %q, want plain", got)
	}
}
