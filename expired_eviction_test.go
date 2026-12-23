package incache

import (
	"math/rand"
	"testing"
	"time"
)

// These tests cover eviction in the presence of expired entries. They
// backdate expireAt directly instead of sleeping, so none of them depend on
// timing.

// expireNow backdates every entry that has a TTL, as if it had just lapsed.
func (c *LRUCache[K, V]) expireNow() {
	for _, s := range c.shards {
		s.mu.Lock()
		for _, e := range s.m {
			if e.expireAt > 0 {
				e.expireAt = 1
			}
		}
		s.mu.Unlock()
	}
}

func (c *LFUCache[K, V]) expireNow() {
	for _, s := range c.shards {
		s.mu.Lock()
		for _, e := range s.items {
			if e.expireAt > 0 {
				e.expireAt = 1
			}
		}
		s.mu.Unlock()
	}
}

func (c *MCache[K, V]) expireNow() {
	for _, s := range c.shards {
		s.mu.Lock()
		for k, v := range s.m {
			if v.expireAt > 0 {
				v.expireAt = 1
				s.m[k] = v
			}
		}
		s.mu.Unlock()
	}
}

type expirableCache interface {
	Cache[int, int]
	expireNow()
}

func expirableCaches() []struct {
	name string
	new  func(size int) expirableCache
} {
	return []struct {
		name string
		new  func(size int) expirableCache
	}{
		{"LRU", func(size int) expirableCache { return NewLRU[int, int](size) }},
		{"LFU", func(size int) expirableCache { return NewLFU[int, int](size) }},
	}
}

// TestEviction_ExpiredEntriesDoNotPinCapacity guards a regression where an
// LFU cache never evicted expired entries that had built up a high
// frequency. New keys start at frequency 1, so they evicted each other while
// the dead entries held on to the rest of the cache, and a working set a
// tenth of the cache's size got a 0% hit rate.
func TestEviction_ExpiredEntriesDoNotPinCapacity(t *testing.T) {
	for _, tc := range expirableCaches() {
		for _, size := range []int{100, largeCacheSize} {
			c := tc.new(size)
			for i := 0; i < size; i++ {
				c.SetWithTimeout(i, i, time.Hour)
				c.Get(i)
				c.Get(i)
			}
			c.expireNow()

			before := c.Stats()
			const rounds = 50
			for round := 0; round < rounds; round++ {
				for k := size; k < size+size/10; k++ {
					if _, ok := c.Get(k); !ok {
						c.Set(k, k)
					}
				}
			}
			after := c.Stats()

			// Only the first round has to miss, which is a 98% hit rate.
			// The margin leaves room for the odd live entry that sampling
			// fails to protect.
			got := Stats{Hits: after.Hits - before.Hits, Misses: after.Misses - before.Misses}.HitRate()
			if got < 0.9 {
				t.Errorf("%s size=%d: hit rate = %.2f after the old entries expired, want >= 0.90", tc.name, size, got)
			}
		}
	}
}

// TestEviction_PrefersExpiredOverLive checks that a live entry which the
// policy would evict next survives while the cache still holds expired
// entries. Fewer live entries than evictSampleSize exist at every insert, so
// each sample is certain to include an expired one.
func TestEviction_PrefersExpiredOverLive(t *testing.T) {
	const size = 50
	for _, tc := range expirableCaches() {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.new(size)

			// Oldest and least used: the first choice of both policies.
			c.Set(0, 0)
			for i := 1; i < size; i++ {
				c.SetWithTimeout(i, i, time.Hour)
				c.Get(i)
			}
			c.expireNow()

			for i := 1; i < evictSampleSize; i++ {
				c.Set(size+i, i)
			}

			if !c.Contains(0) {
				t.Error("live entry was evicted while expired entries remained")
			}
			for i := 1; i < evictSampleSize; i++ {
				if !c.Contains(size + i) {
					t.Errorf("new entry %d was evicted while expired entries remained", size+i)
				}
			}
			if got := c.Len(); got != size {
				t.Errorf("Len() = %d, want %d", got, size)
			}
			if got, want := c.Stats().Evictions, uint64(evictSampleSize-1); got != want {
				t.Errorf("Evictions = %d, want %d", got, want)
			}
		})
	}
}

// TestEviction_UnexpiredTTLKeepsPolicyOrder checks that merely having a TTL
// does not make an entry more likely to be evicted.
func TestEviction_UnexpiredTTLKeepsPolicyOrder(t *testing.T) {
	const size = 50
	for _, tc := range expirableCaches() {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.new(size)
			for i := 0; i < size; i++ {
				c.SetWithTimeout(i, i, time.Hour)
			}
			// All entries share one frequency, so both policies evict in
			// insertion order.
			for i := 0; i < size; i++ {
				c.Set(size+i, i)
				if c.Contains(i) {
					t.Fatalf("entry %d should have been evicted by insert %d", i, i)
				}
				if i+1 < size && !c.Contains(i+1) {
					t.Fatalf("entry %d was evicted out of order by insert %d", i+1, i)
				}
			}
		})
	}
}

// TestLFU_SetOnExpiredKeyResetsFrequency checks that writing to an expired
// key starts over at frequency 1, as NotFoundSet already did, rather than
// inheriting the frequency of the entry that expired.
func TestLFU_SetOnExpiredKeyResetsFrequency(t *testing.T) {
	const reused, other = 1, 2
	c := NewLFU[int, int](2)

	c.SetWithTimeout(reused, 1, time.Hour)
	for i := 0; i < 10; i++ {
		c.Get(reused)
	}
	c.expireNow()
	c.Set(reused, 2) // back to frequency 1

	c.Set(other, 1)
	c.Get(other) // frequency 2

	c.Set(3, 3)
	if c.Contains(reused) {
		t.Error("rewritten key kept the frequency of its expired entry")
	}
	if !c.Contains(other) {
		t.Error("the more frequently used key was evicted")
	}
}

// TestTTLCount_MatchesEntries churns the caches through every path that adds,
// updates or removes an entry, and checks the per-shard TTL counter that
// decides whether eviction looks for expired entries at all.
func TestTTLCount_MatchesEntries(t *testing.T) {
	for _, tc := range expirableCaches() {
		t.Run(tc.name, func(t *testing.T) {
			r := rand.New(rand.NewSource(1))
			c := tc.new(64)
			for i := 0; i < 20_000; i++ {
				k := r.Intn(100)
				switch r.Intn(8) {
				case 0, 1:
					c.Set(k, i)
				case 2:
					c.SetWithTimeout(k, i, time.Hour)
				case 3:
					c.SetWithTimeout(k, i, []time.Duration{time.Hour, forever, -1}[r.Intn(3)])
				case 4:
					c.NotFoundSetWithTimeout(k, i, time.Hour)
				case 5:
					c.Get(k)
				case 6:
					c.Delete(k)
				case 7:
					switch r.Intn(50) {
					case 0:
						c.Purge()
					case 1:
						c.expireNow()
					default:
						c.Peek(k)
					}
				}

				got, want := ttlCounts(t, c)
				if got != want {
					t.Fatalf("after %d operations: ttlCount = %d, but %d entries have a TTL", i+1, got, want)
				}
			}
		})
	}
}

// ttlCounts returns the shards' summed ttlCount and the number of entries
// that actually have a TTL.
func ttlCounts(t *testing.T, c expirableCache) (counter, actual int) {
	t.Helper()
	switch c := c.(type) {
	case *LRUCache[int, int]:
		for _, s := range c.shards {
			counter += s.ttlCount
			for _, e := range s.m {
				if e.expireAt > 0 {
					actual++
				}
			}
		}
	case *LFUCache[int, int]:
		for _, s := range c.shards {
			counter += s.ttlCount
			for _, e := range s.items {
				if e.expireAt > 0 {
					actual++
				}
			}
		}
	default:
		t.Fatalf("unexpected cache type %T", c)
	}
	return counter, actual
}
