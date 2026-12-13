package incache

import (
	"bytes"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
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
type flightGroup[K comparable, V any] struct {
	mu sync.Mutex
	m  map[K]*call[V]
}

// do runs fn for k, or waits for and returns the result of an already
// in-flight call for the same key. A panic or runtime.Goexit from fn propagates
// to the leader and every caller coalesced on that key.
func (g *flightGroup[K, V]) do(k K, fn func() (V, error)) (V, error) {
	g.mu.Lock()
	if c, ok := g.m[k]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		if err, ok := c.err.(*panicError); ok {
			panic(err)
		}
		if c.err == errGoexit {
			runtime.Goexit()
		}
		return c.val, c.err
	}

	c := new(call[V])
	c.wg.Add(1)
	if g.m == nil {
		g.m = make(map[K]*call[V])
	}
	g.m[k] = c
	g.mu.Unlock()

	normalReturn := false
	defer func() {
		panicValue := recover()
		if panicValue != nil {
			c.err = newPanicError(panicValue)
		} else if !normalReturn {
			c.err = errGoexit
		}

		g.mu.Lock()
		delete(g.m, k)
		c.wg.Done()
		g.mu.Unlock()

		if panicValue != nil {
			panic(c.err)
		}
	}()

	c.val, c.err = fn()
	normalReturn = true
	return c.val, c.err
}
