package incache

import (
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
