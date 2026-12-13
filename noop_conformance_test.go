package incache

import (
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type noopConformanceResult struct {
	getValue           int
	getOK              bool
	peekValue          int
	peekOK             bool
	contains           bool
	notFoundSet        bool
	notFoundSetTimeout bool
	len                int
	count              int
	keysNonNil         bool
	keysLen            int
	allNonNil          bool
	allLen             int
	stats              Stats
	sequentialValues   [2]int
	sequentialCalls    int
	errorsPropagated   [2]bool
	burstCalls         int32
	burstAllSucceeded  bool
	burstStored        bool
}

func runNoopConformance(t *testing.T, c Cache[string, int]) noopConformanceResult {
	t.Helper()
	var result noopConformanceResult
	result.getValue, result.getOK = c.Get("missing")
	result.peekValue, result.peekOK = c.Peek("missing")
	result.contains = c.Contains("missing")
	result.notFoundSet = c.NotFoundSet("missing", 1)
	result.notFoundSetTimeout = c.NotFoundSetWithTimeout("missing", 1, time.Minute)
	c.Set("key", 1)
	c.SetWithTimeout("key-ttl", 2, time.Minute)
	c.Delete("key")
	c.Purge()
	result.len = c.Len()
	result.count = c.Count()
	result.keysNonNil = c.Keys() != nil
	result.keysLen = len(c.Keys())
	all := c.GetAll()
	result.allNonNil = all != nil
	result.allLen = len(all)
	result.stats = c.Stats()

	for i := range result.sequentialValues {
		value, err := c.GetOrSet("sequential", func() (int, error) {
			result.sequentialCalls++
			return (i + 1) * 11, nil
		})
		if err == nil {
			result.sequentialValues[i] = value
		}
	}

	sentinel := errors.New("load failed")
	_, err := c.GetOrSet("error", func() (int, error) { return 0, sentinel })
	result.errorsPropagated[0] = errors.Is(err, sentinel)
	_, err = c.GetOrSetWithTimeout("error-ttl", func() (int, error) { return 0, sentinel }, time.Minute)
	result.errorsPropagated[1] = errors.Is(err, sentinel)

	const callers = 20
	var loads atomic.Int32
	ready := make(chan struct{}, callers)
	start := make(chan struct{})
	entered := make(chan struct{})
	release := make(chan struct{})
	results := make([]bool, callers)
	var wg sync.WaitGroup
	var enteredOnce sync.Once
	wg.Add(callers)
	for i := range callers {
		go func(i int) {
			defer wg.Done()
			ready <- struct{}{}
			<-start
			value, err := c.GetOrSet("burst", func() (int, error) {
				loads.Add(1)
				enteredOnce.Do(func() { close(entered) })
				<-release
				return 77, nil
			})
			results[i] = err == nil && value == 77
		}(i)
	}
	for range callers {
		<-ready
	}
	close(start)
	<-entered
	if !waitForFlightWaiters(callers - 1) {
		close(release)
		wg.Wait()
		t.Fatal("timed out waiting for GetOrSet callers to join the in-flight call")
	}
	close(release)
	wg.Wait()

	result.burstCalls = loads.Load()
	result.burstAllSucceeded = true
	for _, succeeded := range results {
		result.burstAllSucceeded = result.burstAllSucceeded && succeeded
	}
	_, result.burstStored = c.Get("burst")
	return result
}

func waitForFlightWaiters(want int) bool {
	deadline := time.Now().Add(5 * time.Second)
	stacks := make([]byte, 1<<20)
	for {
		n := runtime.Stack(stacks, true)
		if strings.Count(string(stacks[:n]), "sync.(*WaitGroup).Wait") >= want {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		runtime.Gosched()
	}
}

func TestNoopCache_SizeZeroConformance(t *testing.T) {
	factories := []struct {
		name string
		new  func() Cache[string, int]
	}{
		{"LRU", func() Cache[string, int] { return NewLRU[string, int](0) }},
		{"LFU", func() Cache[string, int] { return NewLFU[string, int](0) }},
		{"MCache", func() Cache[string, int] { return NewManual[string, int](0, 0) }},
		{"Noop", func() Cache[string, int] { return NewNoop[string, int]() }},
	}

	want := noopConformanceResult{
		keysNonNil:        true,
		allNonNil:         true,
		sequentialValues:  [2]int{11, 22},
		sequentialCalls:   2,
		errorsPropagated:  [2]bool{true, true},
		burstCalls:        1,
		burstAllSucceeded: true,
	}
	for _, factory := range factories {
		t.Run(factory.name, func(t *testing.T) {
			if got := runNoopConformance(t, factory.new()); got != want {
				t.Errorf("size-zero conformance = %+v, want %+v", got, want)
			}
		})
	}
}

func TestNoopCache_GetOrSet_PanicDoesNotHangSubsequentCall(t *testing.T) {
	c := NewNoop[string, string]()

	var panicked any
	func() {
		defer func() {
			panicked = recover()
		}()
		_, _ = c.GetOrSet("key", func() (string, error) {
			panic("boom")
		})
	}()
	if panicked == nil {
		t.Fatal("expected first GetOrSet to panic")
	}

	type result struct {
		value string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := c.GetOrSet("key", func() (string, error) {
			return "recovered", nil
		})
		done <- result{value: value, err: err}
	}()

	select {
	case got := <-done:
		if got.err != nil || got.value != "recovered" {
			t.Fatalf("second GetOrSet = (%q, %v), want (recovered, nil)", got.value, got.err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("second GetOrSet hung after first loader panicked")
	}
}
