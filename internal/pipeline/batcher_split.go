package pipeline

import (
	"slices"
	"time"
)

type splitPlan uint8

const (
	noSplit splitPlan = iota
	cpuTails
	cpuBands
	splitHalves
)

// Zero denotes the widest run; negative keys are narrower padding bands.
// On CPU, displaced scalar tails need their own reduction groups (positive
// keys). A halves plan has just one narrower band and no displaced tails
// that require separate runs.
func (p splitPlan) rowGroup(n, width int) int {
	if p == splitHalves {
		if n <= width/2 {
			return -1
		}
		return 0
	}
	if limit := tailLimit(n); limit != 0 && limit < width {
		return limit
	}
	key := 0
	if p == cpuBands {
		for n <= width/2 && width-n >= 32 {
			key--
			width /= 2
		}
	}
	return key
}

func (b *Batcher) splitPlan(batch []batchItem, window batchShape) splitPlan {
	if b.maxBatchTokens <= 0 || window.rows <= len(batch) {
		return noSplit
	}
	if b.cuda || (len(batch) == 1 && window.tokens <= b.maxBatchTokens) {
		return b.halvesPlan(batch, window)
	}

	// Keep oversized CPU commands and windows containing single-text
	// requests intact unless a row crosses a reduction boundary.
	plan := cpuTails
	if len(batch) > 1 {
		plan = cpuBands
		for i := range batch {
			if len(batch[i].encs) == 1 {
				plan = cpuTails
				break
			}
		}
	}
	for i := range batch {
		for _, enc := range batch[i].encs {
			if plan.rowGroup(len(enc.InputIDs), window.width) != 0 {
				return plan
			}
		}
	}
	return noSplit
}

// Pay for a second run only if it saves a quarter of the padded work
// and at least 64 CPU or 512 CUDA slots. Total padding bounds savings,
// but only CUDA can skip the row scan: CPU tails take precedence.
func (b *Batcher) halvesPlan(batch []batchItem, window batchShape) splitPlan {
	padded := int64(window.rows) * int64(window.width)
	minSaved := max(int64(64), (padded+3)/4)
	if b.cuda {
		minSaved = max(minSaved, 512)
		if padded-int64(window.tokens) < minSaved {
			return noSplit
		}
	}
	shortRows, shortWidth := 0, 0
	for i := range batch {
		for _, enc := range batch[i].encs {
			n := len(enc.InputIDs)
			if !b.cuda && cpuTails.rowGroup(n, window.width) != 0 {
				return cpuTails
			}
			if n <= window.width/2 {
				shortRows++
				shortWidth = max(shortWidth, n)
			}
		}
	}
	if int64(shortRows)*int64(window.width-shortWidth) >= minSaved {
		return splitHalves
	}
	return noSplit
}

// runSplit partitions only an already closed window. First occurrence
// fixes run order, never map iteration order.
func (b *Batcher) runSplit(batch []batchItem, window batchShape, plan splitPlan) {
	type row struct{ request, index int }
	var groups [][]row
	var largest int
	byWidth := make(map[int]int)
	results := make([]Response, len(batch))
	vectors := make([][]byte, window.rows)
	var byDeadline []int
	for i := range batch {
		if !batch[i].req.Deadline.IsZero() {
			if byDeadline == nil {
				byDeadline = make([]int, 0, len(batch)-i)
			}
			byDeadline = append(byDeadline, i)
		}
		encs := batch[i].encs
		results[i].Embeddings = vectors[:len(encs):len(encs)]
		vectors = vectors[len(encs):]
		for j, enc := range encs {
			key := plan.rowGroup(len(enc.InputIDs), window.width)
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

	// All callers wait for the whole window. Preserve its latest nonzero
	// deadline even for groups missing that caller's rows. Order candidates
	// once so each failed or abandoned caller is discarded at most once.
	slices.SortFunc(byDeadline, func(i, j int) int {
		return batch[j].req.Deadline.Compare(batch[i].req.Deadline)
	})
	encs := make([]Encoding, 0, largest)
	for _, group := range groups {
		live := group[:0]
		encs = encs[:0]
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
		var deadline time.Time
		for len(byDeadline) > 0 {
			i := byDeadline[0]
			req := &batch[i].req
			if results[i].Err == nil && (req.Ctx == nil || req.Ctx.Err() == nil) {
				deadline = req.Deadline
				break
			}
			byDeadline = byDeadline[1:]
		}
		part := b.infer(encs, []time.Time{deadline}, tokens)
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
