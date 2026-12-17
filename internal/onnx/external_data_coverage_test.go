package onnx

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func externalEntry(k, v string) []byte {
	return pbStringField(pbStringField(nil, 1, k), 2, v)
}

func externalTensorBytes(dataLocation uint64, locations ...string) []byte {
	var tensor []byte
	for _, loc := range locations {
		tensor = append(tensor, pbBytesField(nil, 13, externalEntry("location", loc))...)
	}
	if dataLocation != 0 {
		tensor = append(tensor, pbVarintField(nil, 14, dataLocation)...)
	}
	return tensor
}

func externalModelBytes(graph []byte) []byte {
	model := pbVarintField(nil, 1, 8)
	return append(model, pbBytesField(nil, 7, graph)...)
}

func TestExternalDataFilesFromDataBranches(t *testing.T) {
	if got := ExternalDataFilesFromData([]byte("not protobuf"), "/tmp/model.onnx"); got != nil {
		t.Fatalf("plain data locations = %v, want nil", got)
	}
	// Empty, absolute, escaping, current-dir, and duplicate locations.
	tensor := externalTensorBytes(1, "", "/abs/weights", "../escape/weights", ".", "shared.data", "shared.data")
	graph := pbBytesField(nil, 5, tensor)
	files := ExternalDataFilesFromData(externalModelBytes(graph), "/models/model.onnx")
	if len(files) != 1 || files[0] != "/models/shared.data" {
		t.Fatalf("files = %v, want [/models/shared.data]", files)
	}

	dir := t.TempDir()
	plain := filepath.Join(dir, "plain.onnx")
	if err := os.WriteFile(plain, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if files, err := ExternalDataFiles(plain); err != nil || files != nil {
		t.Fatalf("ExternalDataFiles(plain) = %v/%v, want nil/nil", files, err)
	}
}

func TestExternalDataLocationsReturnsNilOnMalformedGraph(t *testing.T) {
	// Root protobuf malformed.
	if got := externalDataLocations([]byte{0}); got != nil {
		t.Fatalf("malformed root = %v, want nil", got)
	}
	// Root graph field contains malformed initializer.
	badGraph := pbBytesField(nil, 5, []byte{0x08})
	if got := externalDataLocations(externalModelBytes(badGraph)); got != nil {
		t.Fatalf("malformed graph = %v, want nil", got)
	}
	// Valid graph with an external initializer near every container node.
	node := pbBytesField(nil, 1, pbBytesField(nil, 5, pbBytesField(nil, 5, externalTensorBytes(1, "node.data"))))
	sparse := pbBytesField(nil, 15, pbBytesField(nil, 1, externalTensorBytes(1, "sparse.data")))
	graph := append(node, pbBytesField(nil, 5, externalTensorBytes(1, "graph.data"))...)
	graph = append(graph, sparse...)
	innerGraph := pbBytesField(nil, 5, externalTensorBytes(1, "attr-graph.data"))
	attrGraph := pbBytesField(nil, 1, pbBytesField(nil, 5, pbBytesField(nil, 6, innerGraph)))
	graph = append(graph, attrGraph...)
	attrSparse := pbBytesField(nil, 1, pbBytesField(nil, 5, pbBytesField(nil, 22, pbBytesField(nil, 1, externalTensorBytes(1, "attr-sparse.data")))))
	graph = append(graph, attrSparse...)
	// Ignore non-external data_location.
	graph = append(graph, pbBytesField(nil, 5, externalTensorBytes(0, "inline.data"))...)
	got := externalDataLocations(externalModelBytes(graph))
	slices.Sort(got)
	want := []string{"attr-graph.data", "attr-sparse.data", "graph.data", "node.data", "sparse.data"}
	if !slices.Equal(got, want) {
		t.Fatalf("locations = %v, want %v", got, want)
	}
}

func TestWalkProtobufBranches(t *testing.T) {
	always := func(int, int, uint64, []byte) bool { return true }
	never := func(int, int, uint64, []byte) bool { return false }
	validWire1 := append([]byte{0x09}, make([]byte, 8)...)
	validWire5 := append([]byte{0x0d}, make([]byte, 4)...)
	cases := []struct {
		name string
		data []byte
		fn   func(int, int, uint64, []byte) bool
		want bool
	}{
		{"empty", nil, always, true},
		{"zero tag", []byte{0}, always, false},
		{"wire0 value truncated", []byte{0x08}, always, false},
		{"wire0 true", pbVarintField(nil, 1, 5), always, true},
		{"wire0 reject", pbVarintField(nil, 1, 5), never, false},
		{"wire1 truncated", []byte{0x09, 1}, always, false},
		{"wire1 true", validWire1, always, true},
		{"wire1 reject", validWire1, never, false},
		{"wire2 length truncated", []byte{0x0a, 0x05, 0x01}, always, false},
		{"wire2 length varint truncated", []byte{0x0a, 0x80}, always, false},
		{"wire2 true", pbBytesField(nil, 1, []byte("x")), always, true},
		{"wire2 reject", pbBytesField(nil, 1, []byte("x")), never, false},
		{"wire5 truncated", []byte{0x0d, 1}, always, false},
		{"wire5 true", validWire5, always, true},
		{"wire5 reject", validWire5, never, false},
		{"wire3 invalid", []byte{0x0b}, always, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pbWalk(tc.data, tc.fn); got != tc.want {
				t.Fatalf("pbWalk = %v, want %v", got, tc.want)
			}
		})
	}
	if _, _, ok := pbReadVarint(nil); ok {
		t.Fatal("empty varint parsed")
	}
	if v, n, ok := pbReadVarint([]byte{0x96, 0x01}); !ok || v != 150 || n != 2 {
		t.Fatalf("varint = %d/%d/%v, want 150/2/true", v, n, ok)
	}
	long := []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01}
	if _, _, ok := pbReadVarint(long); ok {
		t.Fatal("overlong varint parsed")
	}
}

func TestWalkGraphNodeAttributeSparseBranches(t *testing.T) {
	locs := []string{}
	if walkGraphProto(nil, &locs, 65) || walkNodeProto(nil, &locs, 65) || walkAttributeProto(nil, &locs, 65) {
		t.Fatal("depth guard did not reject")
	}
	if walkGraphProto([]byte{0x08}, &locs, 0) {
		t.Fatal("malformed graph accepted")
	}
	if !walkGraphProto(pbVarintField(nil, 2, 1), &locs, 0) {
		t.Fatal("non-length graph field rejected")
	}
	for _, field := range []int{1, 5, 15} {
		if walkGraphProto(pbBytesField(nil, field, []byte{0x08}), &locs, 0) {
			t.Fatalf("malformed graph field %d accepted", field)
		}
	}

	if walkNodeProto([]byte{0x08}, &locs, 0) {
		t.Fatal("malformed node accepted")
	}
	if !walkNodeProto(pbVarintField(nil, 1, 1), &locs, 0) {
		t.Fatal("non-attribute node field rejected")
	}
	if walkNodeProto(pbBytesField(nil, 5, []byte{0x08}), &locs, 0) {
		t.Fatal("malformed node attribute accepted")
	}

	if walkAttributeProto([]byte{0x08}, &locs, 0) {
		t.Fatal("malformed attribute accepted")
	}
	if !walkAttributeProto(pbVarintField(nil, 5, 1), &locs, 0) {
		t.Fatal("non-length attribute field rejected")
	}
	if walkAttributeProto(pbBytesField(nil, 5, []byte{0x08}), &locs, 0) {
		t.Fatal("malformed attr tensor accepted")
	}
	if walkAttributeProto(pbBytesField(nil, 6, []byte{0x08}), &locs, 0) {
		t.Fatal("malformed attr graph accepted")
	}
	if walkAttributeProto(pbBytesField(nil, 22, []byte{0x08}), &locs, 0) {
		t.Fatal("malformed attr sparse tensor accepted")
	}
	if !walkAttributeProto(append(pbBytesField(nil, 5, externalTensorBytes(1, "a.data")), pbBytesField(nil, 6, pbBytesField(nil, 5, externalTensorBytes(1, "b.data")))...), &locs, 0) {
		t.Fatal("valid attr rejected")
	}

	if walkSparseTensorProto([]byte{0x08}, &locs) {
		t.Fatal("malformed sparse accepted")
	}
	if !walkSparseTensorProto(pbVarintField(nil, 1, 1), &locs) {
		t.Fatal("non-length sparse field rejected")
	}
	if !walkSparseTensorProto(pbBytesField(nil, 3, []byte("x")), &locs) {
		t.Fatal("unknown sparse field rejected")
	}
	if walkSparseTensorProto(pbBytesField(nil, 1, []byte{0x08}), &locs) {
		t.Fatal("malformed sparse tensor accepted")
	}
	if !walkSparseTensorProto(pbBytesField(nil, 2, externalTensorBytes(1, "sparse.data")), &locs) {
		t.Fatal("valid sparse tensor rejected")
	}

	if walkTensorProto([]byte{0x08}, &locs) {
		t.Fatal("malformed tensor accepted")
	}
	if walkTensorProto(pbBytesField(nil, 13, []byte{0x08}), &locs) {
		t.Fatal("malformed external entry accepted")
	}
	nonWire2Entry := append(pbVarintField(nil, 3, 1), externalEntry("other", "x")...)
	nonWire2Entry = append(nonWire2Entry, externalEntry("location", "")...)
	if !walkTensorProto(append(pbBytesField(nil, 13, nonWire2Entry), pbVarintField(nil, 14, 1)...), &locs) {
		t.Fatal("valid tensor with ignored entries rejected")
	}
	if !walkTensorProto(externalTensorBytes(0, "ignored.data"), &locs) {
		t.Fatal("non-external tensor rejected")
	}
}
