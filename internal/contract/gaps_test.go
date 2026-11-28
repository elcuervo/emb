package contract

import (
	"encoding/json"
	"testing"
)

// TestRenderReportsAnUnencodableDoc covers Render's error path: a doc carrying
// malformed raw JSON cannot be marshalled, and the caller must see why.
func TestRenderReportsAnUnencodableDoc(t *testing.T) {
	orig := Docs
	t.Cleanup(func() { Docs = orig })
	Docs = append(append([]Doc(nil), orig...), Doc{Name: "BROKEN", ReplySchema: json.RawMessage("{not json")})

	out, err := Render()
	if err == nil {
		t.Fatalf("Render accepted a malformed reply schema, bytes=%d", len(out))
	}
	if out != nil {
		t.Fatalf("Render returned %d bytes alongside the error", len(out))
	}
}
