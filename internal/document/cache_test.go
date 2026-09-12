package document

import (
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func TestCacheKeyDependsOnContentAndLanguages(t *testing.T) {
	a := cacheKey([]byte("hello"), "eng")
	b := cacheKey([]byte("hello"), "eng")
	c := cacheKey([]byte("hello"), "deu")
	d := cacheKey([]byte("world"), "eng")
	if a != b {
		t.Fatal("same content+languages must yield the same key")
	}
	if a == c {
		t.Fatal("different languages must yield different keys")
	}
	if a == d {
		t.Fatal("different content must yield different keys")
	}
}

func TestLRUCachePutGet(t *testing.T) {
	c := NewLRUCache(2)
	d1 := &ir.Document{ID: "1"}
	c.Put("a", d1)
	got, ok := c.Get("a")
	if !ok || got != d1 {
		t.Fatalf("expected hit for a, got ok=%v", ok)
	}
	if _, ok := c.Get("missing"); ok {
		t.Fatal("unexpected hit for missing key")
	}
}

func TestLRUCacheEvictsLeastRecentlyUsed(t *testing.T) {
	c := NewLRUCache(2)
	c.Put("a", &ir.Document{ID: "a"})
	c.Put("b", &ir.Document{ID: "b"})
	// Touch "a" so "b" becomes the LRU entry.
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a should still be present")
	}
	c.Put("c", &ir.Document{ID: "c"}) // evicts b
	if _, ok := c.Get("b"); ok {
		t.Fatal("b should have been evicted")
	}
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a should be retained (recently used)")
	}
	if _, ok := c.Get("c"); !ok {
		t.Fatal("c should be present")
	}
	if c.Len() != 2 {
		t.Fatalf("expected 2 entries, got %d", c.Len())
	}
}

func TestNewLRUCacheZeroIsNilAndSafe(t *testing.T) {
	var c *LRUCache = NewLRUCache(0)
	if c != nil {
		t.Fatal("capacity 0 must return nil (caching disabled)")
	}
	// nil cache must be safe to call.
	if _, ok := c.Get("x"); ok {
		t.Fatal("nil cache Get must miss")
	}
	c.Put("x", &ir.Document{})
	if c.Len() != 0 {
		t.Fatal("nil cache Len must be 0")
	}
}
