package document

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"sync"

	"github.com/cognita/cognita/internal/ir"
)

// Cache stores parsed IR keyed by a content+options fingerprint. Because the
// code pipeline is deterministic, a hit is always a valid substitute for a
// re-parse. Implementations must be safe for concurrent use.
type Cache interface {
	Get(key string) (*ir.Document, bool)
	Put(key string, doc *ir.Document)
}

// cacheKey fingerprints the inputs that determine a code-pipeline result: the
// document bytes and the effective OCR language spec. Mode is always "code"
// for cached entries (the VLM path is non-deterministic and never cached).
func cacheKey(data []byte, languages string) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) + "|" + languages
}

// LRUCache is a bounded, in-memory, least-recently-used Cache. It caps the
// number of stored documents (not their total size), so pick a capacity that
// suits your memory budget for the documents you parse.
//
// It is instance-local: in a multi-instance deployment each replica keeps its
// own cache. Swap in a shared implementation (Redis/Mongo) behind the Cache
// interface for cross-instance hits.
type LRUCache struct {
	mu    sync.Mutex
	cap   int
	ll    *list.List
	items map[string]*list.Element
}

type lruEntry struct {
	key string
	doc *ir.Document
}

// NewLRUCache returns an LRU cache holding up to capacity documents. A
// capacity <= 0 disables caching (returns nil).
func NewLRUCache(capacity int) *LRUCache {
	if capacity <= 0 {
		return nil
	}
	return &LRUCache{cap: capacity, ll: list.New(), items: map[string]*list.Element{}}
}

func (c *LRUCache) Get(key string) (*ir.Document, bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.ll.MoveToFront(el)
	return el.Value.(*lruEntry).doc, true
}

func (c *LRUCache) Put(key string, doc *ir.Document) {
	if c == nil || doc == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.ll.MoveToFront(el)
		el.Value.(*lruEntry).doc = doc
		return
	}
	el := c.ll.PushFront(&lruEntry{key: key, doc: doc})
	c.items[key] = el
	for c.ll.Len() > c.cap {
		oldest := c.ll.Back()
		if oldest == nil {
			break
		}
		c.ll.Remove(oldest)
		delete(c.items, oldest.Value.(*lruEntry).key)
	}
}

// Len reports the number of cached documents (for metrics/tests).
func (c *LRUCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ll.Len()
}
