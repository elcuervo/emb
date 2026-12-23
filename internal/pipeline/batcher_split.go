package pipeline

import "time"

// Displaced scalar tails always need their own reduction group (positive
// keys). In shared multi-text windows, keep short rows out of the widest
// run too: halve the band ceiling while the gap is at least 32 slots.
// Zero denotes the widest run; negative keys are narrower padding bands.
func rowGroup(n, width int, bands bool) int {
	if limit := tailLimit(n); limit != 0 && limit < width {
		return limit
	}
	key := 0
	if bands {
		for n <= width/2 && width-n >= 32 {
			key--
			width /= 2
		}
	}
	return key
}

// Keep lone commands and windows containing single-text requests on the
// original path unless a row crosses a reduction boundary.
func splitPlan(batch []batchItem, width int) (split, bands bool) {
	bands = len(batch) > 1
	for i := range batch {
		if len(batch[i].encs) == 1 {
			bands = false
			break
		}
	}
	for i := range batch {
		for _, enc := range batch[i].encs {
			if rowGroup(len(enc.InputIDs), width, bands) != 0 {
				return true, bands
			}
		}
	}
	return false, false
}

// runSplit partitions only an already closed window. First occurrence
// fixes run order, never map iteration order.
func (b *Batcher) runSplit(batch []batchItem, window batchShape, bands bool) {
	type row struct{ request, index int }
	var groups [][]row
	var largest int
	byWidth := make(map[int]int)
	results := make([]Response, len(batch))
	vectors := make([][]byte, window.rows)
	for i := range batch {
		encs := batch[i].encs
		results[i].Embeddings = vectors[:len(encs):len(encs)]
		vectors = vectors[len(encs):]
		for j, enc := range encs {
			key := rowGroup(len(enc.InputIDs), window.width, bands)
			g, ok := byWidth[key]
			if !ok {
				g = len(groups)
				byWidth[key] = g
				groups = append(groups, nil)
			}
			groups[g] = append(groups[g], row{i, j})
			largest = max(largest, len(groups[g]))
		}
	}

	encs := make([]Encoding, 0, largest)
	deadlines := make([]time.Time, 0, len(batch))
	for _, group := range groups {
		// A failed or abandoned command must not consume another admission
		// or contribute a deadline to an unrelated command's run.
		live := group[:0]
		encs = encs[:0]
		deadlines = deadlines[:0]
		tokens, prev := 0, -1
		for _, r := range group {
			i := r.request
			it := &batch[i]
			if prev != i {
				prev = i
				if results[i].Err == nil && it.req.Ctx != nil {
					if err := it.req.Ctx.Err(); err != nil {
						results[i].Err = err
						b.errors.Add(1)
					}
				}
				if results[i].Err == nil {
					deadlines = append(deadlines, it.req.Deadline)
				}
			}
			if results[i].Err != nil {
				continue
			}
			enc := it.encs[r.index]
			encs = append(encs, enc)
			tokens += len(enc.InputIDs)
			live = append(live, r)
		}
		if len(live) == 0 {
			continue
		}
		part := b.infer(encs, deadlines, tokens)
		prev = -1
		for j, r := range live {
			out := &results[r.request]
			if prev != r.request {
				prev = r.request
				out.AdmissionWait += part.AdmissionWait
				out.Run += part.Run
				out.Err = part.Err
			}
			if part.Err == nil {
				out.Embeddings[r.index] = part.Embeddings[j]
			}
		}
	}
	for i, out := range results {
		if out.Err != nil {
			out.Embeddings = nil
		}
		batch[i].req.Result <- out
	}
}
