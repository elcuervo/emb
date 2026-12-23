package server

import (
	"context"
	"errors"
	"sync"

	"github.com/elcuervo/emb/internal/permit"
	"github.com/elcuervo/emb/internal/pipeline"
	"github.com/elcuervo/emb/internal/registry"
)

const maxTextFills = 4096

type fillKey struct {
	entry *registry.ModelEntry
	key   string
}

type textFills struct {
	mu     sync.Mutex
	active map[fillKey]*textFill
	onJoin func(model string) // test gate, installed before serving
}

// Only the owner writes the outcome. Closing done publishes it even when
// the cache cannot retain the bytes or evicts them before a waiter resumes.
type textFill struct {
	done  chan struct{}
	value []byte
	err   error
	retry bool
}

type textMiss struct {
	index int
	key   string
	fill  *textFill
	owner bool // a nil fill with owner set means ordinary, unregistered work
}

// Reserve after resolution and quarantine admission. The second lookup and
// retirement serialize with each other, closing the miss-to-claim gap.
// Independent retries can become owners, but never wait on or replace a
// newer fill. If one exists they use the same unregistered path as overflow.
func (s *Server) reserveText(entry *registry.ModelEntry, m *textMiss, join bool) []byte {
	id := fillKey{entry, m.key}
	s.fills.mu.Lock()
	defer s.fills.mu.Unlock()
	f := s.fills.active[id]
	if join && f != nil {
		m.fill = f
		return nil
	}
	if value, ok := s.cache.lookup(m.key, false); ok {
		return value
	}
	m.owner = true
	if f == nil && len(s.fills.active) < maxTextFills {
		if s.fills.active == nil {
			s.fills.active = make(map[fillKey]*textFill)
		}
		m.fill = &textFill{done: make(chan struct{})}
		s.fills.active[id] = m.fill
	}
	return nil
}

func (s *Server) finishText(entry *registry.ModelEntry, m textMiss, value []byte, err error, retry bool) {
	if err == nil {
		s.cache.Set(m.key, value)
	}
	if f := m.fill; f != nil {
		f.value, f.err, f.retry = value, err, retry
		s.fills.mu.Lock()
		delete(s.fills.active, fillKey{entry, m.key})
		s.fills.mu.Unlock()
		close(f.done)
	}
}

func (s *Server) awaitText(ctx context.Context, entry *registry.ModelEntry, m textMiss) ([]byte, bool, error) {
	if s.fills.onJoin != nil {
		s.fills.onJoin(entry.Name)
	}
	f := m.fill
	// Local duplicates already have their owner's result. A deadline that
	// elapsed during admitted work must not turn that success into a refusal.
	select {
	case <-f.done:
	default:
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	if f.err == nil {
		s.cache.perModel(entry.Name).joined.Add(1)
	}
	return f.value, f.retry, f.err
}

type textBatch struct {
	texts   []string
	results [][]byte
	misses  []textMiss
	owned   []string
	attr    requestAttribution
}

func (b *textBatch) claim(s *Server, entry *registry.ModelEntry, i int) {
	m := &b.misses[i]
	if len(b.misses) > 1 && entry.BatchDeterminism != "passed" {
		// A batch-sensitive graph must see its original neighbors.
		m.owner = true
	} else if hit := s.reserveText(entry, m, true); hit != nil {
		b.results[m.index] = hit
		b.attr.cachedTexts++
	}
	if m.owner {
		if b.owned == nil {
			b.owned = make([]string, 0, len(b.misses))
		}
		b.owned = append(b.owned, b.texts[m.index])
	}
}

func (s *Server) resolveTextMiss(ctx context.Context, entry *registry.ModelEntry, text, key string) ([]byte, requestAttribution, error) {
	b := textBatch{texts: []string{text}, results: make([][]byte, 1), misses: []textMiss{{key: key}}}
	b.claim(s, entry, 0)
	err := b.complete(ctx, s, entry)
	return b.results[0], b.attr, err
}

func (b *textBatch) submit(ctx context.Context, s *Server, entry *registry.ModelEntry, owned []string, misses []textMiss) error {
	resp, err := entry.Pool.EmbedContext(ctx, owned)
	if err == nil {
		err = resp.Err
	}
	retry := err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		(len(owned) > 1 && !errors.Is(err, permit.ErrBusy) && !errors.Is(err, pipeline.ErrClosed)))
	row := 0
	for _, m := range misses {
		if !m.owner {
			continue
		}
		if err == nil {
			b.results[m.index] = resp.Embeddings[row]
			row++
		}
		s.finishText(entry, m, b.results[m.index], err, retry)
	}
	if err != nil {
		return err
	}
	b.attr.dispatchWait += resp.DispatchWait
	b.attr.admissionWait += resp.AdmissionWait
	b.attr.run += resp.Run
	b.attr.attributed = true
	return nil
}

// Publish every owned key before waiting on any other owner. Two commands
// may have reserved opposite halves of [A,B] and [B,A].
func (b *textBatch) complete(ctx context.Context, s *Server, entry *registry.ModelEntry) error {
	if len(b.owned) > 0 {
		if err := b.submit(ctx, s, entry, b.owned, b.misses); err != nil {
			return err
		}
	}
	for _, m := range b.misses {
		if m.owner || m.fill == nil {
			continue
		}
		value, retry, err := s.awaitText(ctx, entry, m)
		if retry {
			if err := ctx.Err(); err != nil {
				return err
			}
			// Recheck the cache, then make at most one independent attempt
			// with this caller's original deadline and no sibling inputs.
			own := textMiss{index: m.index, key: m.key}
			if hit := s.reserveText(entry, &own, false); hit != nil {
				b.results[m.index] = hit
				b.attr.cachedTexts++
				b.attr.attributed = true
			} else if err := b.submit(ctx, s, entry, b.texts[m.index:m.index+1], []textMiss{own}); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		b.results[m.index] = value
	}
	if b.attr.cachedTexts == len(b.texts) {
		b.attr.attributed = true
	}
	return nil
}
