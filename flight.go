package incache

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
)

var errGoexit = errors.New("runtime.Goexit was called")

type panicError struct {
	value any
	stack []byte
}

func (p *panicError) Error() string {
	return fmt.Sprintf("%v\n\n%s", p.value, p.stack)
}

func (p *panicError) Unwrap() error {
	err, ok := p.value.(error)
	if !ok {
		return nil
	}
	return err
}

func newPanicError(value any) error {
	stack := debug.Stack()
	if line := bytes.IndexByte(stack, '\n'); line >= 0 {
		stack = stack[line+1:]
	}
	return &panicError{value: value, stack: stack}
}

// call represents an in-flight or completed invocation of a GetOrSet
// compute function for one key.
type call[V any] struct {
	wg  sync.WaitGroup
	val V
	err error

	// forgotten is set once a write to the key has outdated this call: its
	// result may predate the write, so it must not be cached. Shards set it
	// with both their own lock and the group's lock held, so either one is
	// enough to read it. NoopCache has no shard and uses the group's lock.
	//
	// A call for an unfindable key starts out forgotten: it is never in the
	// map, so nobody can join it, and its result is not cached.
	forgotten bool
}

// flightGroup coalesces concurrent calls for the same key into a single
// invocation of the caller-supplied function. Each cache shard owns one group:
// different shards can resolve misses independently, while a key always maps
// to the same shard and therefore remains coalesced. This is the same pattern
// golang.org/x/sync/singleflight implements; it's hand-rolled here to keep
// this module dependency-free.
//
// A flightGroup only guards the bookkeeping map, never the function call
// itself: the map lock is released before fn runs and re-acquired only to
// remove the completed entry, so a slow fn for one key never blocks callers
// working on other keys.
//
// Shards call forget while holding their own lock, so the lock order is shard
// first, group second. do never takes a shard lock while holding the group's.
type flightGroup[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]*call[V]
	// n mirrors len(m) so that writes can skip mu when nothing is in flight.
	n atomic.Int64
}

// join returns the in-flight call for k. If there is none it registers a new
// one, and the caller is its leader: it must run the call and then remove it.
//
// The unlock is deferred because the lookup itself can panic, when K is an
// interface type and k holds an unhashable value such as a slice. A caller that
// recovers must not leave the group locked, or every later call would hang.
func (g *flightGroup[K, V]) join(k K) (c *call[V], leader bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if c, ok := g.m[k]; ok {
		return c, false
	}

	c = new(call[V])
	c.wg.Add(1)
	if unfindable(k) {
		c.forgotten = true
		return c, true
	}
	if g.m == nil {
		g.m = make(map[K]*call[V])
	}
	g.m[k] = c
	g.n.Store(int64(len(g.m)))
	return c, true
}

// do runs fn for k, or waits for and returns the result of an already
// in-flight call for the same key. A panic or runtime.Goexit from fn propagates
// to the leader and every caller coalesced on that key.
//
// fn receives its own call so that it can check, under the shard lock, whether
// the call has been forgotten before caching the result.
func (g *flightGroup[K, V]) do(k K, fn func(*call[V]) (V, error)) (V, error) {
	c, leader := g.join(k)
	if !leader {
		c.wg.Wait()
		if err, ok := c.err.(*panicError); ok {
			panic(err)
		}
		if c.err == errGoexit {
			runtime.Goexit()
		}
		return c.val, c.err
	}

	normalReturn := false
	defer func() {
		panicValue := recover()
		if panicValue != nil {
			c.err = newPanicError(panicValue)
		} else if !normalReturn {
			c.err = errGoexit
		}

		g.mu.Lock()
		// A forgotten call is no longer in the map, and k may already belong
		// to a newer call that must stay joinable.
		if !c.forgotten {
			delete(g.m, k)
			g.n.Store(int64(len(g.m)))
		}
		c.wg.Done()
		g.mu.Unlock()

		if panicValue != nil {
			panic(c.err)
		}
	}()

	c.val, c.err = fn(c)
	normalReturn = true
	return c.val, c.err
}

// forget detaches the in-flight call for k, if there is one, because k is being
// written or deleted. Callers already waiting on it still get its result, but
// the result is not cached and later callers start a new call.
//
// A shard must call this while holding its lock, in the same critical section
// as the write itself. A leader checks forgotten and stores its result under
// that same lock, so it either stores before the write, which then replaces
// the value, or sees that it was forgotten.
//
// Reading n without mu is safe. If it is 0, any call not yet registered will
// run its loader after this point, and so after whatever change to the backing
// data the caller made before writing to the cache.
func (g *flightGroup[K, V]) forget(k K) {
	if g.n.Load() == 0 {
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	if c, ok := g.m[k]; ok {
		c.forgotten = true
		delete(g.m, k)
		g.n.Store(int64(len(g.m)))
	}
}

// forgetAll is forget for every in-flight call.
func (g *flightGroup[K, V]) forgetAll() {
	if g.n.Load() == 0 {
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	for _, c := range g.m {
		c.forgotten = true
	}
	clear(g.m)
	g.n.Store(0)
}
