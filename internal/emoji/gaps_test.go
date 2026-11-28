package emoji

import (
	"errors"
	"strings"
	"testing"
)

// TestParseRefusesANameTooLongAcrossLabels covers the total-name limit: each
// label fits the transport, but their sum does not.
func TestParseRefusesANameTooLongAcrossLabels(t *testing.T) {
	labels := make([]string, 5)
	for i := range labels {
		labels[i] = strings.Repeat("a", MaxLabelBytes-3)
	}
	if _, err := Parse(labels); !errors.Is(err, ErrTooLong) {
		t.Fatalf("Parse = %v, want %v", err, ErrTooLong)
	}
}

// TestVocabQuerySurfacesParseErrors covers Query's error passthrough.
func TestVocabQuerySurfacesParseErrors(t *testing.T) {
	if _, err := (Vocab{}).Query(nil); !errors.Is(err, ErrEmpty) {
		t.Fatalf("Query(nil) = %v, want %v", err, ErrEmpty)
	}
}

// TestLoadReportsAnUnreadableAsset covers Load's read-error path.
func TestLoadReportsAnUnreadableAsset(t *testing.T) {
	_, err := Load(t.TempDir() + "/missing.json")
	if err == nil || !strings.Contains(err.Error(), "read vocabulary") {
		t.Fatalf("Load = %v, want a read-vocabulary error", err)
	}
}

// TestIndexDimReportsConstructionWidth covers Dim.
func TestIndexDimReportsConstructionWidth(t *testing.T) {
	ix, err := NewIndex(Vocab{}, 3, nil)
	if err != nil {
		t.Fatalf("NewIndex: %v", err)
	}
	if got := ix.Dim(); got != 3 {
		t.Fatalf("Dim = %d, want 3", got)
	}
}
