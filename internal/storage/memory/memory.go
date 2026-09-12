// Package memory implements storage.Store in process memory with a
// bounded capacity (oldest documents are evicted first). It is the default
// backend: zero configuration, suitable for development and single-node
// deployments where the store is a cache in front of re-parsing.
package memory

import (
	"sort"
	"sync"
	"time"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/storage"
)

// Store is a bounded in-memory document store.
type Store struct {
	mu      sync.RWMutex
	max     int
	docs    map[string]*entry
	counter uint64 // insertion order for stable eviction and listing
}

type entry struct {
	owner   string
	doc     *ir.Document
	summary storage.Summary
	seq     uint64
}

// New creates a store holding at most max documents (default 100 when
// max <= 0).
func New(max int) *Store {
	if max <= 0 {
		max = 100
	}
	return &Store{max: max, docs: map[string]*entry{}}
}

// key namespaces a document id under its owner so ids never collide across
// accounts and a lookup can't cross owners.
func key(ownerID, id string) string { return ownerID + "\x00" + id }

func (s *Store) Put(ownerID string, doc *ir.Document, name string) (storage.Summary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sum := storage.Summary{
		ID:           doc.ID,
		Name:         name,
		SourceFormat: doc.SourceFormat,
		Title:        doc.Metadata.Title,
		PageCount:    doc.Metadata.PageCount,
		StoredAt:     time.Now().UTC(),
	}
	s.counter++
	s.docs[key(ownerID, doc.ID)] = &entry{owner: ownerID, doc: doc, summary: sum, seq: s.counter}
	s.evictLocked()
	return sum, nil
}

func (s *Store) Get(ownerID, id string) (*ir.Document, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.docs[key(ownerID, id)]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return e.doc, nil
}

func (s *Store) List(ownerID string) []storage.Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries := make([]*entry, 0, len(s.docs))
	for _, e := range s.docs {
		if e.owner == ownerID {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].seq > entries[j].seq })
	out := make([]storage.Summary, len(entries))
	for i, e := range entries {
		out[i] = e.summary
	}
	return out
}

func (s *Store) Delete(ownerID, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.docs, key(ownerID, id))
}

// evictLocked drops the oldest entries beyond capacity.
func (s *Store) evictLocked() {
	for len(s.docs) > s.max {
		var oldest string
		var oldestSeq uint64 = ^uint64(0)
		for id, e := range s.docs {
			if e.seq < oldestSeq {
				oldest, oldestSeq = id, e.seq
			}
		}
		delete(s.docs, oldest)
	}
}
