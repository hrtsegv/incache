package incache

import (
	"math"
	"testing"
	"time"
)

// These tests cover the TTL values at the edges: too long to represent, zero,
// and negative.

const forever = time.Duration(math.MaxInt64)

// checkPresent fails unless every method that can see an entry agrees that k
// is present with value want. They used to disagree about an entry whose
// expiration time had overflowed.
func checkPresent(t *testing.T, c Cache[string, int], k string, want int) {
	t.Helper()
	if v, ok := c.Get(k); !ok || v != want {
		t.Errorf("Get = (%d, %v), want (%d, true)", v, ok, want)
	}
	if v, ok := c.Peek(k); !ok || v != want {
		t.Errorf("Peek = (%d, %v), want (%d, true)", v, ok, want)
	}
	if !c.Contains(k) {
		t.Error("Contains = false, want true")
	}
	if n := c.Count(); n != 1 {
		t.Errorf("Count = %d, want 1", n)
	}
	if keys := c.Keys(); len(keys) != 1 || keys[0] != k {
		t.Errorf("Keys = %v, want [%s]", keys, k)
	}
	if all := c.GetAll(); len(all) != 1 || all[k] != want {
		t.Errorf("GetAll = %v, want map[%s:%d]", all, k, want)
	}
	if c.NotFoundSet(k, want+1) {
		t.Error("NotFoundSet overwrote an entry that is still present")
	}
}

func checkAbsent(t *testing.T, c Cache[string, int], k string) {
	t.Helper()
	if v, ok := c.Peek(k); ok {
		t.Errorf("Peek = (%d, true), want the key to be absent", v)
	}
	if n := c.Len(); n != 0 {
		t.Errorf("Len = %d, want 0", n)
	}
}

func TestTTL_NeverExpires(t *testing.T) {
	ttls := map[string]time.Duration{
		"zero":      0,
		"longest":   forever,
		"250 years": 250 * 365 * 24 * time.Hour, // past the last representable expiration time
	}
	setters := map[string]func(c Cache[string, int], ttl time.Duration){
		"SetWithTimeout": func(c Cache[string, int], ttl time.Duration) {
			c.SetWithTimeout("k", 1, ttl)
		},
		"SetWithTimeout over a live TTL": func(c Cache[string, int], ttl time.Duration) {
			c.SetWithTimeout("k", 0, time.Hour)
			c.SetWithTimeout("k", 1, ttl)
		},
		"NotFoundSetWithTimeout": func(c Cache[string, int], ttl time.Duration) {
			c.NotFoundSetWithTimeout("k", 1, ttl)
		},
		"GetOrSetWithTimeout": func(c Cache[string, int], ttl time.Duration) {
			_, _ = c.GetOrSetWithTimeout("k", func() (int, error) { return 1, nil }, ttl)
		},
	}
	for cacheName, newCache := range storingCaches() {
		for ttlName, ttl := range ttls {
			for setterName, set := range setters {
				t.Run(cacheName+"/"+ttlName+"/"+setterName, func(t *testing.T) {
					c := newCache()
					set(c, ttl)
					checkPresent(t, c, "k", 1)
				})
			}
		}
	}
}

func TestTTL_NegativeSetRemoves(t *testing.T) {
	for _, ttl := range []time.Duration{-1, -5 * time.Minute, math.MinInt64} {
		for name, newCache := range storingCaches() {
			t.Run(name+"/"+ttl.String(), func(t *testing.T) {
				c := newCache()
				c.SetWithTimeout("k", 1, ttl)
				checkAbsent(t, c, "k")

				c.Set("k", 1)
				c.SetWithTimeout("k", 2, ttl)
				checkAbsent(t, c, "k")

				c.SetWithTimeout("k", 1, time.Hour)
				c.SetWithTimeout("k", 2, ttl)
				checkAbsent(t, c, "k")

				if n := c.Stats().Evictions; n != 0 {
					t.Errorf("Evictions = %d, want 0: nothing was evicted for capacity", n)
				}
			})
		}
	}
}

// TestTTL_NegativeSetDoesNotEvict checks that an entry that is not stored does
// not cost another entry its place in a full cache.
func TestTTL_NegativeSetDoesNotEvict(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    Cache[string, int]
	}{
		{"LRU", NewLRU[string, int](2)},
		{"LFU", NewLFU[string, int](2)},
		{"MCache", NewManual[string, int](2, 0)},
	} {
		tc.c.Set("a", 1)
		tc.c.Set("b", 1)
		tc.c.SetWithTimeout("k", 1, -time.Second)
		tc.c.NotFoundSetWithTimeout("k", 1, -time.Second)
		_, _ = tc.c.GetOrSetWithTimeout("k", func() (int, error) { return 1, nil }, -time.Second)
		if !tc.c.Contains("a") || !tc.c.Contains("b") {
			t.Errorf("%s: an entry that was not stored evicted a live one", tc.name)
		}
	}
}

func TestTTL_NegativeNotFoundSetAddsNothing(t *testing.T) {
	for name, newCache := range storingCaches() {
		t.Run(name, func(t *testing.T) {
			c := newCache()
			if c.NotFoundSetWithTimeout("k", 1, -time.Second) {
				t.Error("returned true for a missing key, but nothing was added")
			}
			checkAbsent(t, c, "k")

			// Like any other NotFoundSet, it leaves an existing entry alone.
			c.Set("k", 1)
			if c.NotFoundSetWithTimeout("k", 2, -time.Second) {
				t.Error("returned true for an existing key")
			}
			checkPresent(t, c, "k", 1)
		})
	}
}

func TestTTL_NegativeGetOrSetIsNotCached(t *testing.T) {
	for name, newCache := range storingCaches() {
		t.Run(name, func(t *testing.T) {
			c := newCache()
			loads := 0
			load := func() (int, error) { loads++; return loads, nil }

			for want := 1; want <= 2; want++ {
				v, err := c.GetOrSetWithTimeout("k", load, -time.Second)
				if v != want || err != nil {
					t.Errorf("load %d returned (%d, %v), want (%d, nil)", want, v, err, want)
				}
				checkAbsent(t, c, "k")
			}

			c.Set("k", 10)
			if v, _ := c.GetOrSetWithTimeout("k", load, -time.Second); v != 10 || loads != 2 {
				t.Errorf("with a cached value: got %d after %d loads, want 10 after 2", v, loads)
			}
			checkPresent(t, c, "k", 10)
		})
	}
}

func TestExpiryFor(t *testing.T) {
	untilLimit := time.Duration(math.MaxInt64 - time.Now().UnixNano())

	if got := expiryFor(0); got != 0 {
		t.Errorf("expiryFor(0) = %d, want 0", got)
	}
	if got := expiryFor(untilLimit - time.Hour); got <= 0 {
		t.Errorf("just below the limit: expireAt = %d, want a positive time", got)
	}
	if got := expiryFor(untilLimit + time.Hour); got != 0 {
		t.Errorf("just above the limit: expireAt = %d, want 0 (never expires)", got)
	}

	before := time.Now().Add(time.Minute).UnixNano()
	got := expiryFor(time.Minute)
	after := time.Now().Add(time.Minute).UnixNano()
	if got < before || got > after {
		t.Errorf("expiryFor(1m) = %d, want between %d and %d", got, before, after)
	}
}
