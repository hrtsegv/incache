package incache

import (
	"errors"
	"math"
	"testing"
	"time"
)

// These tests cover keys that satisfy comparable but that a map cannot handle
// normally.

func oddKeyCaches[K comparable]() map[string]func() Cache[K, int] {
	return map[string]func() Cache[K, int]{
		"LRU":          func() Cache[K, int] { return NewLRU[K, int](10) },
		"LRU sharded":  func() Cache[K, int] { return NewLRU[K, int](shardingThreshold) },
		"LRU size 0":   func() Cache[K, int] { return NewLRU[K, int](0) },
		"LFU":          func() Cache[K, int] { return NewLFU[K, int](10) },
		"LFU sharded":  func() Cache[K, int] { return NewLFU[K, int](shardingThreshold) },
		"LFU size 0":   func() Cache[K, int] { return NewLFU[K, int](0) },
		"MCache":       func() Cache[K, int] { return NewManual[K, int](10, 0) },
		"MCache shard": func() Cache[K, int] { return NewManual[K, int](shardingThreshold, 0) },
		"MCache size0": func() Cache[K, int] { return NewManual[K, int](0, 0) },
		"NoopCache":    func() Cache[K, int] { return NewNoop[K, int]() },
	}
}

// TestUnhashableKey_DoesNotHangLaterCalls recovers from the panic an unhashable
// key causes and checks that the cache still works. NoopCache and size-0 caches
// used to keep their flight group locked, so the next GetOrSet hung.
func TestUnhashableKey_DoesNotHangLaterCalls(t *testing.T) {
	load := func() (int, error) { return 42, nil }
	calls := map[string]func(c Cache[any, int], k any) (int, error){
		"GetOrSet": func(c Cache[any, int], k any) (int, error) { return c.GetOrSet(k, load) },
		"GetOrSetWithTimeout": func(c Cache[any, int], k any) (int, error) {
			return c.GetOrSetWithTimeout(k, load, time.Minute)
		},
	}

	for name, newCache := range oddKeyCaches[any]() {
		for op, call := range calls {
			t.Run(name+"/"+op, func(t *testing.T) {
				c := newCache()
				func() {
					defer func() {
						if recover() == nil {
							t.Error("an unhashable key did not panic")
						}
					}()
					_, _ = call(c, []int{1})
				}()

				done := make(chan struct{})
				go func() {
					defer close(done)
					if v, err := call(c, "key"); v != 42 || err != nil {
						t.Errorf("later call = (%d, %v), want (42, nil)", v, err)
					}
					c.Delete("key")
				}()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Fatal("later call hung")
				}
			})
		}
	}
}

// A NaN is not equal to itself, so a map can neither find nor delete it. Caches
// used to store such keys anyway and grow past their size.
func TestNaNKey_IsNeverStored(t *testing.T) {
	type point struct{ x, y float64 }

	t.Run("float64", func(t *testing.T) { testNaNKey(t, math.NaN(), 1) })
	t.Run("array", func(t *testing.T) { testNaNKey(t, [2]float64{1, math.NaN()}, [2]float64{1, 2}) })
	t.Run("struct", func(t *testing.T) { testNaNKey(t, point{1, math.NaN()}, point{1, 2}) })
	t.Run("interface", func(t *testing.T) { testNaNKey[any](t, math.NaN(), 1.0) })
}

func testNaNKey[K comparable](t *testing.T, nan, normal K) {
	for name, newCache := range oddKeyCaches[K]() {
		t.Run(name, func(t *testing.T) {
			c := newCache()
			c.Set(normal, 7)
			stored := c.Len() // 0 for the caches that store nothing

			for range 50 {
				c.Set(nan, 1)
				c.SetWithTimeout(nan, 1, time.Minute)
				c.SetWithTimeout(nan, 1, -time.Minute)
				if c.NotFoundSet(nan, 1) {
					t.Fatal("NotFoundSet = true for a key that cannot be stored")
				}
				if c.NotFoundSetWithTimeout(nan, 1, time.Minute) {
					t.Fatal("NotFoundSetWithTimeout = true for a key that cannot be stored")
				}
				c.Delete(nan)
			}
			if _, ok := c.Get(nan); ok {
				t.Error("Get found a NaN key")
			}

			loads := 0
			load := func() (int, error) { loads++; return loads, nil }
			for want := 1; want <= 50; want += 2 {
				if v, err := c.GetOrSet(nan, load); v != want || err != nil {
					t.Fatalf("GetOrSet = (%d, %v), want (%d, nil)", v, err, want)
				}
				if v, err := c.GetOrSetWithTimeout(nan, load, time.Minute); v != want+1 || err != nil {
					t.Fatalf("GetOrSetWithTimeout = (%d, %v), want (%d, nil)", v, err, want+1)
				}
			}

			if n := c.Len(); n != stored {
				t.Errorf("Len = %d, want %d", n, stored)
			}
			if st := c.Stats(); st.Evictions != 0 {
				t.Errorf("NaN keys evicted %d entries", st.Evictions)
			}
			if stored > 0 && !c.Contains(normal) {
				t.Error("the normal entry is gone")
			}
		})
	}
}

// TestNaNKey_FlightGroupStaysEmpty checks that loads for NaN keys leave nothing
// behind, and that their errors and panics reach the caller as usual.
func TestNaNKey_FlightGroupStaysEmpty(t *testing.T) {
	c := NewNoop[float64, int]()
	nan := math.NaN()
	failure := errors.New("failure")

	for range 100 {
		if _, err := c.GetOrSet(nan, func() (int, error) { return 0, failure }); err != failure {
			t.Fatalf("GetOrSet error = %v, want %v", err, failure)
		}
		func() {
			defer func() {
				if err, _ := recover().(error); !errors.Is(err, failure) {
					t.Fatalf("recovered %v, want it to wrap %v", err, failure)
				}
			}()
			_, _ = c.GetOrSet(nan, func() (int, error) { panic(failure) })
		}()
	}

	if n := len(c.flight.m); n != 0 {
		t.Errorf("flight group holds %d completed calls, want 0", n)
	}
}
