package onnx

import (
	"os"
	"path/filepath"
	"strings"
)

// ExternalDataFiles returns the external initializer sidecar paths referenced
// by an ONNX graph, resolved relative to the graph's directory. Graph bytes
// that do not parse as protobuf yield no references so callers can still hash
// the raw graph bytes consistently.
func ExternalDataFiles(modelPath string) ([]string, error) {
	data, err := os.ReadFile(modelPath)
	if err != nil {
		return nil, err
	}
	locs := externalDataLocations(data)
	if len(locs) == 0 {
		return nil, nil
	}
	return ExternalDataFilesFromData(data, modelPath), nil
}

// ExternalDataFilesFromData resolves external initializer sidecar paths from
// already-read graph bytes relative to modelPath's directory.
func ExternalDataFilesFromData(data []byte, modelPath string) []string {
	locs := externalDataLocations(data)
	if len(locs) == 0 {
		return nil
	}
	dir := filepath.Dir(modelPath)
	seen := make(map[string]struct{}, len(locs))
	files := make([]string, 0, len(locs))
	for _, loc := range locs {
		if loc == "" || filepath.IsAbs(loc) {
			continue
		}
		path := filepath.Clean(filepath.Join(dir, loc))
		rel, err := filepath.Rel(dir, path)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		files = append(files, path)
	}
	return files
}

// externalDataLocations parses the ONNX protobuf wire format for TensorProto
// external_data location references whose data_location is EXTERNAL.
func externalDataLocations(data []byte) []string {
	var locs []string
	ok := pbWalk(data, func(field, wire int, _ uint64, b []byte) bool {
		if field == 7 && wire == 2 {
			return walkGraphProto(b, &locs, 0)
		}
		return true
	})
	if !ok {
		return nil
	}
	return locs
}

func walkGraphProto(data []byte, locs *[]string, depth int) bool {
	if depth > 64 {
		return false
	}
	ok := true
	if !pbWalk(data, func(field, wire int, _ uint64, b []byte) bool {
		if wire != 2 {
			return true
		}
		switch field {
		case 1: // GraphProto.node
			if !walkNodeProto(b, locs, depth+1) {
				ok = false
			}
		case 5: // GraphProto.initializer
			if !walkTensorProto(b, locs) {
				ok = false
			}
		case 15: // GraphProto.sparse_initializer
			if !walkSparseTensorProto(b, locs) {
				ok = false
			}
		}
		return ok
	}) {
		return false
	}
	return ok
}

func walkNodeProto(data []byte, locs *[]string, depth int) bool {
	if depth > 64 {
		return false
	}
	ok := true
	if !pbWalk(data, func(field, wire int, _ uint64, b []byte) bool {
		if field == 5 && wire == 2 { // NodeProto.attribute
			if !walkAttributeProto(b, locs, depth+1) {
				ok = false
			}
		}
		return ok
	}) {
		return false
	}
	return ok
}

func walkAttributeProto(data []byte, locs *[]string, depth int) bool {
	if depth > 64 {
		return false
	}
	ok := true
	if !pbWalk(data, func(field, wire int, _ uint64, b []byte) bool {
		if wire != 2 {
			return true
		}
		switch field {
		case 5, 10: // AttributeProto.t / .tensors
			if !walkTensorProto(b, locs) {
				ok = false
			}
		case 6, 11: // AttributeProto.g / .graphs
			if !walkGraphProto(b, locs, depth+1) {
				ok = false
			}
		case 22, 23: // AttributeProto.sparse_tensor / .sparse_tensors
			if !walkSparseTensorProto(b, locs) {
				ok = false
			}
		}
		return ok
	}) {
		return false
	}
	return ok
}

func walkSparseTensorProto(data []byte, locs *[]string) bool {
	ok := true
	if !pbWalk(data, func(field, wire int, _ uint64, b []byte) bool {
		if wire == 2 && (field == 1 || field == 2) { // values / indices TensorProto
			if !walkTensorProto(b, locs) {
				ok = false
			}
		}
		return ok
	}) {
		return false
	}
	return ok
}

func walkTensorProto(data []byte, locs *[]string) bool {
	var dataLocation uint64
	var entries []string
	ok := pbWalk(data, func(field, wire int, u uint64, b []byte) bool {
		switch {
		case field == 14 && wire == 0: // TensorProto.data_location
			dataLocation = u
		case field == 13 && wire == 2: // TensorProto.external_data
			var key, value string
			if !pbWalk(b, func(f, w int, _ uint64, vb []byte) bool {
				if w == 2 {
					switch f {
					case 1:
						key = string(vb)
					case 2:
						value = string(vb)
					}
				}
				return true
			}) {
				return false
			}
			if key == "location" {
				entries = append(entries, value)
			}
		}
		return true
	})
	if !ok {
		return false
	}
	if dataLocation == 1 { // ONNX EXTERNAL
		*locs = append(*locs, entries...)
	}
	return true
}

func pbWalk(data []byte, fn func(field, wire int, u uint64, b []byte) bool) bool {
	i := 0
	for i < len(data) {
		tag, n, ok := pbReadVarint(data[i:])
		if !ok || tag == 0 {
			return false
		}
		i += n
		field, wire := int(tag>>3), int(tag&7)
		switch wire {
		case 0:
			v, m, ok := pbReadVarint(data[i:])
			if !ok {
				return false
			}
			i += m
			if !fn(field, wire, v, nil) {
				return false
			}
		case 1:
			if len(data)-i < 8 {
				return false
			}
			if !fn(field, wire, 0, data[i:i+8]) {
				return false
			}
			i += 8
		case 2:
			length, m, ok := pbReadVarint(data[i:])
			if !ok || length > uint64(len(data)-i-m) {
				return false
			}
			i += m
			if !fn(field, wire, 0, data[i:i+int(length)]) {
				return false
			}
			i += int(length)
		case 5:
			if len(data)-i < 4 {
				return false
			}
			if !fn(field, wire, 0, data[i:i+4]) {
				return false
			}
			i += 4
		case 3:
			consumed, ok := skipProtoGroup(data[i:], field)
			if !ok {
				return false
			}
			i += consumed
		default:
			return false
		}
	}
	return true
}

const maxProtoGroupDepth = 64

func skipProtoGroup(data []byte, groupField int) (int, bool) {
	return skipProtoGroupDepth(data, groupField, 1)
}

func skipProtoGroupDepth(data []byte, groupField, depth int) (int, bool) {
	if depth > maxProtoGroupDepth {
		return 0, false
	}
	i := 0
	for i < len(data) {
		tag, n, ok := pbReadVarint(data[i:])
		if !ok || tag == 0 {
			return 0, false
		}
		i += n
		field, wire := int(tag>>3), int(tag&7)
		switch wire {
		case 0:
			_, m, ok := pbReadVarint(data[i:])
			if !ok {
				return 0, false
			}
			i += m
		case 1:
			if len(data)-i < 8 {
				return 0, false
			}
			i += 8
		case 2:
			length, m, ok := pbReadVarint(data[i:])
			if !ok || length > uint64(len(data)-i-m) {
				return 0, false
			}
			i += m + int(length)
		case 3:
			consumed, ok := skipProtoGroupDepth(data[i:], field, depth+1)
			if !ok {
				return 0, false
			}
			i += consumed
		case 4:
			if field != groupField {
				return 0, false
			}
			return i, true
		case 5:
			if len(data)-i < 4 {
				return 0, false
			}
			i += 4
		default:
			return 0, false
		}
	}
	return 0, false
}

func pbReadVarint(data []byte) (uint64, int, bool) {
	var v uint64
	for i := 0; i < len(data) && i < 10; i++ {
		b := data[i]
		v |= uint64(b&0x7f) << (7 * i)
		if b < 0x80 {
			return v, i + 1, true
		}
	}
	return 0, 0, false
}
