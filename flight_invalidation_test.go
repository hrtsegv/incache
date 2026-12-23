package incache

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These tests cover writes that land while a GetOrSet loader for the same key
// is still running. The loader may have read its value before the write, so
// its result must not end up in the cache, and callers arriving after the
// write must not be handed it either.

const (
	flightKey  = "k"
	valueOld   = 1
	valueNew   = 2
	valueFresh = 3
)

// storingCaches returns every cache type that stores values, both below and
// above the sharding threshold.
func storingCaches() map[string]func() Cache[string, int] {
	return map[string]func() Cache[string, int]{
		"LRU":            func() Cache[string, int] { return NewLRU[string, int](10) },
		"LFU":            func() Cache[string, int] { return NewLFU[string, int](10) },
		"MCache":         func() Cache[string, int] { return NewManual[string, int](10, 0) },
		"LRU/sharded":    func() Cache[string, int] { return NewLRU[string, int](largeCacheSize) },
		"LFU/sharded":    func() Cache[string, int] { return NewLFU[string, int](largeCacheSize) },
		"MCache/sharded": func() Cache[string, int] { return NewManual[string, int](largeCacheSize, 0) },
	}
}

// disabledCaches returns every cache that stores nothing but still coalesces.
func disabledCaches() map[string]func() Cache[string, int] {
	return map[string]func() Cache[string, int]{
		"LRU(0)":    func() Cache[string, int] { return NewLRU[string, int](0) },
		"LFU(0)":    func() Cache[string, int] { return NewLFU[string, int](0) },
		"MCache(0)": func() Cache[string, int] { return NewManual[string, int](0, 0) },
		"Noop":      func() Cache[string, int] { return NewNoop[string, int]() },
	}
}

type getOrSetFunc func(c Cache[string, int], k string, fn func() (int, error)) (int, error)

func getOrSetVariants() map[string]getOrSetFunc {
	return map[string]getOrSetFunc{
		"GetOrSet": func(c Cache[string, int], k string, fn func() (int, error)) (int, error) {
			return c.GetOrSet(k, fn)
		},
		"GetOrSetWithTimeout": func(c Cache[string, int], k string, fn func() (int, error)) (int, error) {
			return c.GetOrSetWithTimeout(k, fn, time.Hour)
		},
	}
}

// heldLoad is a GetOrSet call whose loader is running but has not returned.
type heldLoad struct {
	release func()
	result  chan int
}

// holdLoad starts a GetOrSet for k and returns once its loader is running.
func holdLoad(c Cache[string, int], k string, value int, getOrSet getOrSetFunc) heldLoad {
	entered, release, result := make(chan struct{}), make(chan struct{}), make(chan int, 1)
	go func() {
		v, _ := getOrSet(c, k, func() (int, error) {
			close(entered)
			<-release
			return value, nil
		})
		result <- v
	}()
	<-entered
	return heldLoad{release: func() { close(release) }, result: result}
}

func TestGetOrSet_WriteDuringLoadWins(t *testing.T) {
	writes := []struct {
		name    string
		write   func(c Cache[string, int])
		present bool // whether the write leaves valueNew behind
	}{
		{"Delete", func(c Cache[string, int]) { c.Delete(flightKey) }, false},
		{"Purge", func(c Cache[string, int]) { c.Purge() }, false},
		{"Set", func(c Cache[string, int]) { c.Set(flightKey, valueNew) }, true},
		{"SetWithTimeout", func(c Cache[string, int]) { c.SetWithTimeout(flightKey, valueNew, time.Hour) }, true},
		{"SetWithTimeout, already expired", func(c Cache[string, int]) {
			c.SetWithTimeout(flightKey, valueNew, -time.Second)
		}, false},
		{"NotFoundSet", func(c Cache[string, int]) { c.NotFoundSet(flightKey, valueNew) }, true},
		{"NotFoundSetWithTimeout", func(c Cache[string, int]) {
			c.NotFoundSetWithTimeout(flightKey, valueNew, time.Hour)
		}, true},
		// The written value is gone again by the time the loader returns.
		{"Set then Delete", func(c Cache[string, int]) {
			c.Set(flightKey, valueNew)
			c.Delete(flightKey)
		}, false},
	}

	for cacheName, newCache := range storingCaches() {
		for variant, getOrSet := range getOrSetVariants() {
			for _, w := range writes {
				t.Run(cacheName+"/"+variant+"/"+w.name, func(t *testing.T) {
					c := newCache()
					load := holdLoad(c, flightKey, valueOld, getOrSet)
					w.write(c)
					load.release()

					// The caller that ran the loader still gets its value.
					if v := <-load.result; v != valueOld {
						t.Errorf("loading caller got %d, want %d", v, valueOld)
					}
					v, ok := c.Peek(flightKey)
					if ok != w.present || (ok && v != valueNew) {
						t.Errorf("after the load finished, Peek = (%d, %v), want present=%v with value %d", v, ok, w.present, valueNew)
					}
				})
			}
		}
	}
}

// TestGetOrSet_AfterInvalidationLoadsAgain checks that a caller arriving after
// Delete or Purge starts its own load instead of joining the outdated one, and
// that the outdated load finishing first does not disturb the new one.
func TestGetOrSet_AfterInvalidationLoadsAgain(t *testing.T) {
	invalidations := map[string]func(c Cache[string, int]){
		"Delete": func(c Cache[string, int]) { c.Delete(flightKey) },
		"Purge":  func(c Cache[string, int]) { c.Purge() },
	}

	run := func(t *testing.T, c Cache[string, int], invalidate func(Cache[string, int]), stores bool) {
		getOrSet := getOrSetVariants()["GetOrSet"]
		old := holdLoad(c, flightKey, valueOld, getOrSet)
		invalidate(c)

		// holdLoad only returns once its loader runs, so this blocks forever
		// if the second caller joins the first caller's load.
		started := make(chan heldLoad, 1)
		go func() { started <- holdLoad(c, flightKey, valueFresh, getOrSet) }()
		var fresh heldLoad
		select {
		case fresh = <-started:
		case <-time.After(5 * time.Second):
			old.release()
			t.Fatal("a caller arriving after the invalidation joined the outdated load")
		}

		// The outdated load finishing must leave the new one joinable.
		old.release()
		<-old.result
		if v, ok := c.Peek(flightKey); ok {
			t.Errorf("outdated load stored %d", v)
		}
		var extraLoads atomic.Int32
		joined := make(chan int, 1)
		go func() {
			v, _ := c.GetOrSet(flightKey, func() (int, error) {
				extraLoads.Add(1)
				return -1, nil
			})
			joined <- v
		}()
		if !waitForFlightWaiters(1) {
			t.Error("a later caller did not join the current load")
		}

		fresh.release()
		if v := <-fresh.result; v != valueFresh {
			t.Errorf("second loading caller got %d, want %d", v, valueFresh)
		}
		if v := <-joined; v != valueFresh || extraLoads.Load() != 0 {
			t.Errorf("joining caller got %d after %d extra loads, want %d after 0", v, extraLoads.Load(), valueFresh)
		}
		if v, ok := c.Peek(flightKey); ok != stores || (ok && v != valueFresh) {
			t.Errorf("finally Peek = (%d, %v), want present=%v with value %d", v, ok, stores, valueFresh)
		}
	}

	for how, invalidate := range invalidations {
		for name, newCache := range storingCaches() {
			t.Run(name+"/"+how, func(t *testing.T) { run(t, newCache(), invalidate, true) })
		}
		for name, newCache := range disabledCaches() {
			t.Run(name+"/"+how, func(t *testing.T) { run(t, newCache(), invalidate, false) })
		}
	}
}

// TestGetOrSet_UnrelatedWritesKeepLoad checks that a load is only given up for
// writes to its own key: anything else would cost needless reloads.
func TestGetOrSet_UnrelatedWritesKeepLoad(t *testing.T) {
	for name, newCache := range storingCaches() {
		t.Run(name, func(t *testing.T) {
			c := newCache()
			load := holdLoad(c, flightKey, valueOld, getOrSetVariants()["GetOrSet"])
			c.Set("other", valueNew)
			c.NotFoundSet("other", valueNew)
			c.Delete("other")
			c.Get(flightKey)
			c.Peek(flightKey)
			load.release()
			<-load.result

			if v, ok := c.Peek(flightKey); !ok || v != valueOld {
				t.Errorf("Peek = (%d, %v), want (%d, true)", v, ok, valueOld)
			}
		})
	}
}

// TestGetOrSet_NeverOlderThanCompletedWrite runs readers against one writer
// per key that updates a backing store and then invalidates or overwrites the
// cached value. Once that write has completed, no reader starting afterwards
// may see an older version. Most useful under -race.
func TestGetOrSet_NeverOlderThanCompletedWrite(t *testing.T) {
	const (
		keys     = 4
		readers  = 3
		versions = 400
	)
	names := [keys]string{"a", "b", "c", "d"}

	run := func(t *testing.T, c Cache[string, int], write func(c Cache[string, int], k string, version int)) {
		var backend, completed [keys]atomic.Int64
		var stop atomic.Bool
		var stale atomic.Int64
		var readerWG, writerWG sync.WaitGroup

		for k := 0; k < keys; k++ {
			for r := 0; r < readers; r++ {
				readerWG.Add(1)
				go func() {
					defer readerWG.Done()
					for !stop.Load() {
						floor := completed[k].Load()
						v, _ := c.GetOrSet(names[k], func() (int, error) {
							version := backend[k].Load()
							runtime.Gosched() // widen the window between read and store
							return int(version), nil
						})
						if int64(v) < floor {
							stale.Add(1)
						}
						runtime.Gosched() // let the writers run when CPUs are scarce
					}
				}()
			}
			writerWG.Add(1)
			go func() {
				defer writerWG.Done()
				for version := 1; version <= versions; version++ {
					backend[k].Store(int64(version))
					write(c, names[k], version)
					completed[k].Store(int64(version))
					runtime.Gosched()
				}
			}()
		}
		writerWG.Wait()
		stop.Store(true)
		readerWG.Wait()

		if n := stale.Load(); n > 0 {
			t.Errorf("%d reads returned a value older than a completed write", n)
		}
		for k := range names {
			if v, ok := c.Peek(names[k]); ok && v != versions {
				t.Errorf("key %q ended at version %d, want %d", names[k], v, versions)
			}
		}
	}

	del := func(c Cache[string, int], k string, _ int) { c.Delete(k) }
	set := func(c Cache[string, int], k string, version int) { c.Set(k, version) }

	for name, newCache := range storingCaches() {
		t.Run(name+"/Delete", func(t *testing.T) { run(t, newCache(), del) })
		t.Run(name+"/Set", func(t *testing.T) { run(t, newCache(), set) })
	}
	for name, newCache := range disabledCaches() {
		t.Run(name+"/Delete", func(t *testing.T) { run(t, newCache(), del) })
	}
}
