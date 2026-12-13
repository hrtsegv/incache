package incache

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSizeOne_LRU(t *testing.T) {
	c := NewLRU[string, string](1)

	c.Set("a", "1")
	if v, ok := c.Get("a"); !ok || v != "1" {
		t.Fatalf("Get(a) = (%q, %v), want (1, true)", v, ok)
	}

	c.Set("b", "2")
	if _, ok := c.Get("a"); ok {
		t.Errorf("expected a to be evicted once b is set in a size-1 cache")
	}
	if v, ok := c.Get("b"); !ok || v != "2" {
		t.Fatalf("Get(b) = (%q, %v), want (2, true)", v, ok)
	}
	if l := c.Len(); l != 1 {
		t.Errorf("Len() = %d, want 1", l)
	}

	if c.NotFoundSet("b", "x") {
		t.Errorf("NotFoundSet(b) = true, want false for existing key")
	}
	if !c.NotFoundSet("c", "3") {
		t.Fatalf("NotFoundSet(c) = false, want true for new key")
	}
	if _, ok := c.Get("b"); ok {
		t.Errorf("expected b to be evicted after NotFoundSet(c)")
	}
	if v, ok := c.Get("c"); !ok || v != "3" {
		t.Fatalf("Get(c) = (%q, %v), want (3, true)", v, ok)
	}
}

func TestSizeOne_LFU(t *testing.T) {
	c := NewLFU[string, string](1)

	c.Set("a", "1")
	c.Set("b", "2")

	if _, ok := c.Get("a"); ok {
		t.Errorf("expected a to be evicted once b is set in a size-1 cache")
	}
	if v, ok := c.Get("b"); !ok || v != "2" {
		t.Fatalf("Get(b) = (%q, %v), want (2, true)", v, ok)
	}
	if l := c.Len(); l != 1 {
		t.Errorf("Len() = %d, want 1", l)
	}

	if c.NotFoundSet("b", "x") {
		t.Errorf("NotFoundSet(b) = true, want false for existing key")
	}
	if !c.NotFoundSet("c", "3") {
		t.Fatalf("NotFoundSet(c) = false, want true for new key")
	}
	if _, ok := c.Get("b"); ok {
		t.Errorf("expected b to be evicted after NotFoundSet(c)")
	}
	if v, ok := c.Get("c"); !ok || v != "3" {
		t.Fatalf("Get(c) = (%q, %v), want (3, true)", v, ok)
	}
}

func TestSizeOne_MCache(t *testing.T) {
	c := NewManual[string, string](1, 0)

	c.Set("a", "1")
	c.Set("b", "2")

	if _, ok := c.Get("a"); ok {
		t.Errorf("expected a to be evicted once b is set in a size-1 cache")
	}
	if v, ok := c.Get("b"); !ok || v != "2" {
		t.Fatalf("Get(b) = (%q, %v), want (2, true)", v, ok)
	}
	if l := c.Len(); l != 1 {
		t.Errorf("Len() = %d, want 1", l)
	}

	if c.NotFoundSet("b", "x") {
		t.Errorf("NotFoundSet(b) = true, want false for existing key")
	}
	if !c.NotFoundSet("c", "3") {
		t.Fatalf("NotFoundSet(c) = false, want true for new key")
	}
	if _, ok := c.Get("b"); ok {
		t.Errorf("expected b to be evicted after NotFoundSet(c)")
	}
	if v, ok := c.Get("c"); !ok || v != "3" {
		t.Fatalf("Get(c) = (%q, %v), want (3, true)", v, ok)
	}
}

// TestMixedExpiry_Sharded_LRU sets a mix of expiring and non-expiring
// entries into a cache large enough to be sharded (see largeCacheSize in
// sharding_concurrency_test.go), waits for the expiring ones to lapse, and
// checks that GetAll/Keys/Count/Len agree with each other across shards.
func TestMixedExpiry_Sharded_LRU(t *testing.T) {
	c := NewLRU[int, int](largeCacheSize)

	const total = 4000
	for i := 0; i < total; i++ {
		if i%2 == 0 {
			c.SetWithTimeout(i, i, time.Millisecond)
		} else {
			c.Set(i, i)
		}
	}

	time.Sleep(20 * time.Millisecond)

	want := total / 2 // the non-expiring half
	if got := c.Count(); got != want {
		t.Errorf("Count() = %d, want %d", got, want)
	}
	if got := len(c.GetAll()); got != want {
		t.Errorf("len(GetAll()) = %d, want %d", got, want)
	}
	if got := len(c.Keys()); got != want {
		t.Errorf("len(Keys()) = %d, want %d", got, want)
	}
	if got := c.Len(); got != total {
		t.Errorf("Len() = %d, want %d (includes not-yet-swept expired entries)", got, total)
	}
}

func TestMixedExpiry_Sharded_LFU(t *testing.T) {
	c := NewLFU[int, int](largeCacheSize)

	const total = 4000
	for i := 0; i < total; i++ {
		if i%2 == 0 {
			c.SetWithTimeout(i, i, time.Millisecond)
		} else {
			c.Set(i, i)
		}
	}

	time.Sleep(20 * time.Millisecond)

	want := total / 2
	if got := c.Count(); got != want {
		t.Errorf("Count() = %d, want %d", got, want)
	}
	if got := len(c.GetAll()); got != want {
		t.Errorf("len(GetAll()) = %d, want %d", got, want)
	}
	if got := len(c.Keys()); got != want {
		t.Errorf("len(Keys()) = %d, want %d", got, want)
	}
	if got := c.Len(); got != total {
		t.Errorf("Len() = %d, want %d (includes not-yet-swept expired entries)", got, total)
	}
}

func TestMixedExpiry_Sharded_MCache(t *testing.T) {
	c := NewManual[int, int](largeCacheSize, 0)

	const total = 4000
	for i := 0; i < total; i++ {
		if i%2 == 0 {
			c.SetWithTimeout(i, i, time.Millisecond)
		} else {
			c.Set(i, i)
		}
	}

	time.Sleep(20 * time.Millisecond)

	want := total / 2
	if got := c.Count(); got != want {
		t.Errorf("Count() = %d, want %d", got, want)
	}
	if got := len(c.GetAll()); got != want {
		t.Errorf("len(GetAll()) = %d, want %d", got, want)
	}
	if got := len(c.Keys()); got != want {
		t.Errorf("len(Keys()) = %d, want %d", got, want)
	}
	// MCache has no background sweeper here (timeInterval 0), so, like
	// LRU/LFU, Len() still counts the not-yet-swept expired half.
	if got := c.Len(); got != total {
		t.Errorf("Len() = %d, want %d (includes not-yet-swept expired entries)", got, total)
	}
}

func TestSizeZero_AllPolicies(t *testing.T) {
	factories := []struct {
		name string
		new  func() Cache[string, int]
	}{
		{"LRU", func() Cache[string, int] { return NewLRU[string, int](0) }},
		{"LFU", func() Cache[string, int] { return NewLFU[string, int](0) }},
		{"MCache", func() Cache[string, int] { return NewManual[string, int](0, 0) }},
	}

	for _, f := range factories {
		t.Run(f.name, func(t *testing.T) {
			c := f.new()

			// NotFoundSet / NotFoundSetWithTimeout return false and store nothing.
			for i := 0; i < 2; i++ {
				if c.NotFoundSet("nf", 1) {
					t.Errorf("NotFoundSet call %d returned true, want false", i+1)
				}
				if c.NotFoundSetWithTimeout("nft", 2, time.Minute) {
					t.Errorf("NotFoundSetWithTimeout call %d returned true, want false", i+1)
				}
			}
			if _, ok := c.Get("nf"); ok {
				t.Errorf("Get(nf) succeeded on size-0 cache")
			}
			if _, ok := c.Get("nft"); ok {
				t.Errorf("Get(nft) succeeded on size-0 cache")
			}

			// Set / SetWithTimeout / Get / Delete / Purge are safe and retain nothing.
			c.Set("k1", 10)
			c.SetWithTimeout("k2", 20, time.Minute)
			if v, ok := c.Get("k1"); ok || v != 0 {
				t.Errorf("Get(k1) = (%d, %v), want (0, false)", v, ok)
			}
			if v, ok := c.Get("k2"); ok || v != 0 {
				t.Errorf("Get(k2) = (%d, %v), want (0, false)", v, ok)
			}
			c.Delete("k1")
			c.Delete("missing")
			c.Purge()

			// Len, Count, Keys, GetAll report empty (Keys and GetAll non-nil).
			if l := c.Len(); l != 0 {
				t.Errorf("Len() = %d, want 0", l)
			}
			if cnt := c.Count(); cnt != 0 {
				t.Errorf("Count() = %d, want 0", cnt)
			}
			keys := c.Keys()
			if keys == nil || len(keys) != 0 {
				t.Errorf("Keys() = %#v, want non-nil empty slice", keys)
			}
			all := c.GetAll()
			if all == nil || len(all) != 0 {
				t.Errorf("GetAll() = %#v, want non-nil empty map", all)
			}

			// GetOrSet / GetOrSetWithTimeout: sequential calls run loader each time and cache nothing.
			var seqCalls int
			for i := 1; i <= 3; i++ {
				v, err := c.GetOrSet("seq", func() (int, error) {
					seqCalls++
					return i * 10, nil
				})
				if err != nil || v != i*10 {
					t.Fatalf("GetOrSet seq %d = (%d, %v), want (%d, nil)", i, v, err, i*10)
				}
			}
			if seqCalls != 3 {
				t.Errorf("GetOrSet sequential loader calls = %d, want 3", seqCalls)
			}

			var seqTTLCalls int
			for i := 1; i <= 2; i++ {
				v, err := c.GetOrSetWithTimeout("seqttl", func() (int, error) {
					seqTTLCalls++
					return i * 100, nil
				}, time.Minute)
				if err != nil || v != i*100 {
					t.Fatalf("GetOrSetWithTimeout seq %d = (%d, %v), want (%d, nil)", i, v, err, i*100)
				}
			}
			if seqTTLCalls != 2 {
				t.Errorf("GetOrSetWithTimeout sequential loader calls = %d, want 2", seqTTLCalls)
			}

			// Error propagation from loader.
			sentinel := errors.New("load failed")
			if _, err := c.GetOrSet("err", func() (int, error) { return 0, sentinel }); !errors.Is(err, sentinel) {
				t.Errorf("GetOrSet err = %v, want %v", err, sentinel)
			}
			if _, err := c.GetOrSetWithTimeout("errttl", func() (int, error) { return 0, sentinel }, time.Minute); !errors.Is(err, sentinel) {
				t.Errorf("GetOrSetWithTimeout err = %v, want %v", err, sentinel)
			}

			// Concurrent burst on one key coalesces into a single loader call and caches nothing.
			for _, withTTL := range []bool{false, true} {
				const waiters = 16
				var burstCalls atomic.Int32
				entered := make(chan struct{})
				release := make(chan struct{})
				var startWG, doneWG sync.WaitGroup
				startWG.Add(waiters)
				doneWG.Add(waiters)

				for g := 0; g < waiters; g++ {
					go func() {
						defer doneWG.Done()
						startWG.Done()
						loader := func() (int, error) {
							burstCalls.Add(1)
							close(entered)
							<-release
							return 77, nil
						}
						var (
							v   int
							err error
						)
						if withTTL {
							v, err = c.GetOrSetWithTimeout("burst", loader, time.Minute)
						} else {
							v, err = c.GetOrSet("burst", loader)
						}
						if err != nil || v != 77 {
							t.Errorf("concurrent GetOrSet = (%d, %v), want (77, nil)", v, err)
						}
					}()
				}

				startWG.Wait()
				<-entered
				time.Sleep(10 * time.Millisecond)
				close(release)
				doneWG.Wait()

				if got := burstCalls.Load(); got != 1 {
					t.Errorf("withTTL=%v: burst loader calls = %d, want 1", withTTL, got)
				}
				if _, ok := c.Get("burst"); ok {
					t.Errorf("withTTL=%v: expected burst key not to be cached", withTTL)
				}
			}

			if c.Len() != 0 {
				t.Errorf("Len() after GetOrSet tests = %d, want 0", c.Len())
			}

			// Concurrent stress test under -race.
			var stressWG sync.WaitGroup
			for g := 0; g < 16; g++ {
				stressWG.Add(1)
				go func(id int) {
					defer stressWG.Done()
					for i := 0; i < 200; i++ {
						k := "k"
						c.Set(k, id)
						c.SetWithTimeout(k, id, time.Millisecond)
						c.Get(k)
						c.NotFoundSet(k, id)
						c.NotFoundSetWithTimeout(k, id, time.Millisecond)
						_, _ = c.GetOrSet(k, func() (int, error) { return id, nil })
						_, _ = c.GetOrSetWithTimeout(k, func() (int, error) { return id, nil }, time.Millisecond)
						c.Delete(k)
						_ = c.Len()
						_ = c.Count()
						_ = c.Keys()
						_ = c.GetAll()
						if i%50 == 0 {
							c.Purge()
						}
					}
				}(g)
			}
			stressWG.Wait()

			if c.Len() != 0 || c.Count() != 0 {
				t.Errorf("after stress: Len()=%d Count()=%d, want 0", c.Len(), c.Count())
			}
		})
	}
}

func TestSizeZero_MCache_NoGoroutineAndCloseIdempotent(t *testing.T) {
	before := runtime.NumGoroutine()
	c := NewManual[string, int](0, 5*time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("NewManual(0, interval) leaked goroutine: before=%d after=%d", before, after)
	}

	c.Close()
	c.Close() // idempotent
	c.Set("k", 1)
	if _, ok := c.Get("k"); ok {
		t.Errorf("Get after Close returned ok=true")
	}
}

func TestNegativeSizePanics(t *testing.T) {
	assertPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if r := recover(); r == nil {
				t.Errorf("%s: expected panic on negative size, got none", name)
			}
		}()
		fn()
	}

	assertPanics("NewLRU(-1)", func() { NewLRU[string, int](-1) })
	assertPanics("NewLFU(-1)", func() { NewLFU[string, int](-1) })
	assertPanics("NewManual(-1)", func() { NewManual[string, int](-1, 0) })
}

func TestPeekAndContains_AllPolicies(t *testing.T) {
	factories := []struct {
		name string
		new  func(size int) Cache[string, int]
	}{
		{"LRU", func(size int) Cache[string, int] { return NewLRU[string, int](size) }},
		{"LFU", func(size int) Cache[string, int] { return NewLFU[string, int](size) }},
		{"MCache", func(size int) Cache[string, int] { return NewManual[string, int](size, 0) }},
	}

	for _, f := range factories {
		t.Run(f.name, func(t *testing.T) {
			// Size-0 cache.
			z := f.new(0)
			if v, ok := z.Peek("a"); ok || v != 0 {
				t.Errorf("size-0 Peek = (%d, %v), want (0, false)", v, ok)
			}
			if z.Contains("a") {
				t.Errorf("size-0 Contains = true, want false")
			}

			c := f.new(2)
			if v, ok := c.Peek("missing"); ok || v != 0 {
				t.Errorf("Peek(missing) = (%d, %v), want (0, false)", v, ok)
			}
			if c.Contains("missing") {
				t.Errorf("Contains(missing) = true, want false")
			}

			c.Set("a", 1)
			c.SetWithTimeout("ttl", 2, 15*time.Millisecond)

			if v, ok := c.Peek("a"); !ok || v != 1 {
				t.Errorf("Peek(a) = (%d, %v), want (1, true)", v, ok)
			}
			if !c.Contains("a") {
				t.Errorf("Contains(a) = false, want true")
			}

			time.Sleep(30 * time.Millisecond)
			if v, ok := c.Peek("ttl"); ok || v != 0 {
				t.Errorf("Peek(expired ttl) = (%d, %v), want (0, false)", v, ok)
			}
			if c.Contains("ttl") {
				t.Errorf("Contains(expired ttl) = true, want false")
			}

			// Peek and Contains must not affect Stats.
			if st := c.Stats(); st.Hits != 0 || st.Misses != 0 {
				t.Errorf("Peek/Contains affected Stats: %+v, want Hits=0 Misses=0", st)
			}
		})
	}
}

func TestPeekAndContains_DoNotPromoteOrBumpFreq(t *testing.T) {
	// LRU: Peek/Contains on oldest key "a" must not promote it over "b".
	lru := NewLRU[string, int](2)
	lru.Set("a", 1)
	lru.Set("b", 2)
	if v, ok := lru.Peek("a"); !ok || v != 1 {
		t.Fatalf("LRU Peek(a) = (%d, %v), want (1, true)", v, ok)
	}
	if !lru.Contains("a") {
		t.Fatalf("LRU Contains(a) = false, want true")
	}
	lru.Set("c", 3) // must evict "a", not "b"
	if lru.Contains("a") {
		t.Errorf("LRU Peek/Contains promoted 'a'; expected 'a' to be evicted")
	}
	if !lru.Contains("b") || !lru.Contains("c") {
		t.Errorf("expected 'b' and 'c' to remain in LRU")
	}

	// LFU: Peek/Contains on "a" (freq 1) must not bump its frequency above "b" (freq 2).
	lfu := NewLFU[string, int](2)
	lfu.Set("a", 1)
	lfu.Set("b", 2)
	lfu.Get("b") // b now has freq 2, a has freq 1
	for i := 0; i < 5; i++ {
		if v, ok := lfu.Peek("a"); !ok || v != 1 {
			t.Fatalf("LFU Peek(a) = (%d, %v), want (1, true)", v, ok)
		}
		if !lfu.Contains("a") {
			t.Fatalf("LFU Contains(a) = false, want true")
		}
	}
	lfu.Set("c", 3) // must evict "a" (freq 1), not "b" (freq 2)
	if lfu.Contains("a") {
		t.Errorf("LFU Peek/Contains bumped 'a' frequency; expected 'a' to be evicted")
	}
	if !lfu.Contains("b") || !lfu.Contains("c") {
		t.Errorf("expected 'b' and 'c' to remain in LFU")
	}
}

func TestStats_AllPolicies(t *testing.T) {
	factories := []struct {
		name string
		new  func(size int) Cache[string, int]
	}{
		{"LRU", func(size int) Cache[string, int] { return NewLRU[string, int](size) }},
		{"LFU", func(size int) Cache[string, int] { return NewLFU[string, int](size) }},
		{"MCache", func(size int) Cache[string, int] { return NewManual[string, int](size, 0) }},
	}

	for _, f := range factories {
		t.Run(f.name, func(t *testing.T) {
			c := f.new(2)
			c.Set("a", 1)
			c.Set("b", 2)

			c.Get("a")       // hit
			c.Get("b")       // hit
			c.Get("missing") // miss

			c.Set("c", 3) // capacity eviction 1
			c.Set("d", 4) // capacity eviction 2

			c.SetWithTimeout("ttl", 5, 10*time.Millisecond) // capacity eviction 3
			time.Sleep(25 * time.Millisecond)
			c.Get("ttl") // miss (expired)

			st := c.Stats()
			if st.Hits != 2 {
				t.Errorf("Hits = %d, want 2", st.Hits)
			}
			if st.Misses != 2 {
				t.Errorf("Misses = %d, want 2", st.Misses)
			}
			if st.Evictions != 3 {
				t.Errorf("Evictions = %d, want 3", st.Evictions)
			}
		})
	}
}

func TestGetOrSetStats_AllPolicies(t *testing.T) {
	factories := []struct {
		name string
		new  func(size int) Cache[string, int]
	}{
		{"LRU", func(size int) Cache[string, int] { return NewLRU[string, int](size) }},
		{"LFU", func(size int) Cache[string, int] { return NewLFU[string, int](size) }},
		{"MCache", func(size int) Cache[string, int] { return NewManual[string, int](size, 0) }},
	}

	for _, f := range factories {
		t.Run(f.name, func(t *testing.T) {
			// Sequential miss then hit: GetOrSet.
			c := f.new(10)
			if v, err := c.GetOrSet("k", func() (int, error) { return 42, nil }); err != nil || v != 42 {
				t.Fatalf("GetOrSet miss = (%d, %v), want (42, nil)", v, err)
			}
			if v, err := c.GetOrSet("k", func() (int, error) { return 99, nil }); err != nil || v != 42 {
				t.Fatalf("GetOrSet hit = (%d, %v), want (42, nil)", v, err)
			}
			if st := c.Stats(); st.Hits != 1 || st.Misses != 1 {
				t.Errorf("GetOrSet seq Stats = %+v, want Hits=1 Misses=1", st)
			}

			// Sequential miss then hit: GetOrSetWithTimeout.
			ct := f.new(10)
			if v, err := ct.GetOrSetWithTimeout("k", func() (int, error) { return 42, nil }, time.Minute); err != nil || v != 42 {
				t.Fatalf("GetOrSetWithTimeout miss = (%d, %v), want (42, nil)", v, err)
			}
			if v, err := ct.GetOrSetWithTimeout("k", func() (int, error) { return 99, nil }, time.Minute); err != nil || v != 42 {
				t.Fatalf("GetOrSetWithTimeout hit = (%d, %v), want (42, nil)", v, err)
			}
			if st := ct.Stats(); st.Hits != 1 || st.Misses != 1 {
				t.Errorf("GetOrSetWithTimeout seq Stats = %+v, want Hits=1 Misses=1", st)
			}

			// 20 concurrent calls for one missing key: Misses=20, loader runs once.
			for _, withTTL := range []bool{false, true} {
				cc := f.new(10)
				const callers = 20
				var loads atomic.Int32
				entered := make(chan struct{})
				release := make(chan struct{})
				var startWG, doneWG sync.WaitGroup
				startWG.Add(callers)
				doneWG.Add(callers)

				for g := 0; g < callers; g++ {
					go func() {
						defer doneWG.Done()
						startWG.Done()
						loader := func() (int, error) {
							loads.Add(1)
							close(entered)
							<-release
							return 7, nil
						}
						var (
							v   int
							err error
						)
						if withTTL {
							v, err = cc.GetOrSetWithTimeout("burst", loader, time.Minute)
						} else {
							v, err = cc.GetOrSet("burst", loader)
						}
						if err != nil || v != 7 {
							t.Errorf("concurrent GetOrSet = (%d, %v), want (7, nil)", v, err)
						}
					}()
				}

				startWG.Wait()
				<-entered
				time.Sleep(10 * time.Millisecond)
				close(release)
				doneWG.Wait()

				if got := loads.Load(); got != 1 {
					t.Errorf("withTTL=%v: loader calls = %d, want 1", withTTL, got)
				}
				if st := cc.Stats(); st.Hits != 0 || st.Misses != callers {
					t.Errorf("withTTL=%v: burst Stats = %+v, want Hits=0 Misses=%d", withTTL, st, callers)
				}
			}

			// Loader returning error counts exactly one miss and caches nothing.
			ce := f.new(10)
			sentinel := errors.New("boom")
			if _, err := ce.GetOrSet("err", func() (int, error) { return 0, sentinel }); !errors.Is(err, sentinel) {
				t.Fatalf("GetOrSet err = %v, want %v", err, sentinel)
			}
			if _, err := ce.GetOrSetWithTimeout("errttl", func() (int, error) { return 0, sentinel }, time.Minute); !errors.Is(err, sentinel) {
				t.Fatalf("GetOrSetWithTimeout err = %v, want %v", err, sentinel)
			}
			if ce.Len() != 0 {
				t.Errorf("Len() after error = %d, want 0", ce.Len())
			}
			if st := ce.Stats(); st.Hits != 0 || st.Misses != 2 {
				t.Errorf("error Stats = %+v, want Hits=0 Misses=2", st)
			}

			// GetOrSet at size 0 leaves Stats at all zeros.
			z := f.new(0)
			if v, err := z.GetOrSet("k", func() (int, error) { return 1, nil }); err != nil || v != 1 {
				t.Fatalf("size-0 GetOrSet = (%d, %v), want (1, nil)", v, err)
			}
			if st := z.Stats(); st != (Stats{}) {
				t.Errorf("size-0 GetOrSet Stats = %+v, want all zeros", st)
			}
		})
	}
}

func TestSizeZero_Stats_AllPolicies(t *testing.T) {
	factories := []struct {
		name string
		new  func() Cache[string, int]
	}{
		{"LRU", func() Cache[string, int] { return NewLRU[string, int](0) }},
		{"LFU", func() Cache[string, int] { return NewLFU[string, int](0) }},
		{"MCache", func() Cache[string, int] { return NewManual[string, int](0, 0) }},
	}

	for _, f := range factories {
		t.Run(f.name, func(t *testing.T) {
			c := f.new()
			c.Get("k")
			c.Peek("k")
			c.Contains("k")
			c.Set("k", 1)
			c.NotFoundSet("k", 1)
			_, _ = c.GetOrSet("k", func() (int, error) { return 1, nil })

			if st := c.Stats(); st != (Stats{}) {
				t.Errorf("size-0 Stats() = %+v, want all zeros", st)
			}
		})
	}
}
