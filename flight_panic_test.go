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

type getOrSetOperation struct {
	name string
	call func(Cache[string, int], func() (int, error)) (int, error)
}

func getOrSetOperations() []getOrSetOperation {
	return []getOrSetOperation{
		{
			name: "GetOrSet",
			call: func(c Cache[string, int], fn func() (int, error)) (int, error) {
				return c.GetOrSet("shared", fn)
			},
		},
		{
			name: "GetOrSetWithTimeout",
			call: func(c Cache[string, int], fn func() (int, error)) (int, error) {
				return c.GetOrSetWithTimeout("shared", fn, time.Minute)
			},
		},
	}
}

func flightCacheFactories() []struct {
	name string
	new  func() Cache[string, int]
} {
	return []struct {
		name string
		new  func() Cache[string, int]
	}{
		{"LRU", func() Cache[string, int] { return NewLRU[string, int](10) }},
		{"LFU", func() Cache[string, int] { return NewLFU[string, int](10) }},
		{"MCache", func() Cache[string, int] { return NewManual[string, int](10, 0) }},
		{"Noop", func() Cache[string, int] { return NewNoop[string, int]() }},
	}
}

type flightOutcome struct {
	value      int
	err        error
	returned   bool
	panicValue any
}

func captureFlightOutcome(call func() (int, error)) (out flightOutcome) {
	defer func() {
		if value := recover(); value != nil {
			out.panicValue = value
		}
	}()
	out.value, out.err = call()
	out.returned = true
	return out
}

func TestGetOrSet_PanicPropagatesToWaiters(t *testing.T) {
	panicValue := errors.New("loader panic")
	const waiters = 5

	for _, factory := range flightCacheFactories() {
		for _, operation := range getOrSetOperations() {
			t.Run(factory.name+"/"+operation.name, func(t *testing.T) {
				c := factory.new()
				entered := make(chan struct{})
				release := make(chan struct{})
				var loaderCalls atomic.Int32
				var enteredOnce sync.Once
				load := func() (int, error) {
					loaderCalls.Add(1)
					enteredOnce.Do(func() { close(entered) })
					<-release
					panic(panicValue)
				}

				leader := make(chan flightOutcome, 1)
				go func() {
					leader <- captureFlightOutcome(func() (int, error) {
						return operation.call(c, load)
					})
				}()
				<-entered

				followers := make(chan flightOutcome, waiters)
				for i := 0; i < waiters; i++ {
					go func() {
						followers <- captureFlightOutcome(func() (int, error) {
							return operation.call(c, load)
						})
					}()
				}
				if !waitForFlightWaiters(waiters) {
					close(release)
					<-leader
					for i := 0; i < waiters; i++ {
						<-followers
					}
					t.Fatal("waiters did not join the in-flight loader")
				}
				close(release)

				outcomes := make([]flightOutcome, 0, waiters+1)
				outcomes = append(outcomes, <-leader)
				for i := 0; i < waiters; i++ {
					outcomes = append(outcomes, <-followers)
				}
				if got := loaderCalls.Load(); got != 1 {
					t.Fatalf("loader calls = %d, want 1", got)
				}
				for i, outcome := range outcomes {
					assertPanicWrapped(t, i, outcome, panicValue)
				}

				if _, ok := c.Get("shared"); ok {
					t.Fatal("panicking loader result was cached")
				}
				loads := 0
				value, err := c.GetOrSet("shared", func() (int, error) {
					loads++
					return 42, nil
				})
				if err != nil || value != 42 || loads != 1 {
					t.Fatalf("subsequent GetOrSet = (%d, %v), loader calls = %d; want (42, nil), 1", value, err, loads)
				}
			})
		}
	}
}

func assertPanicWrapped(t *testing.T, caller int, outcome flightOutcome, original error) {
	t.Helper()
	if outcome.returned || outcome.panicValue == nil {
		t.Fatalf("caller %d returned (%d, %v) without panicking", caller, outcome.value, outcome.err)
	}
	panicErr, ok := outcome.panicValue.(error)
	if !ok {
		t.Fatalf("caller %d panic value has type %T, want error wrapper", caller, outcome.panicValue)
	}
	var wrapped *panicError
	if !errors.As(panicErr, &wrapped) {
		t.Fatalf("caller %d panic value %T is not *panicError", caller, panicErr)
	}
	if !errors.Is(panicErr, original) {
		t.Fatalf("caller %d panic value %v does not wrap %v", caller, panicErr, original)
	}
	if len(wrapped.stack) == 0 || !strings.Contains(panicErr.Error(), original.Error()) {
		t.Fatalf("caller %d panic wrapper has no original panic value or stack", caller)
	}
}

func TestGetOrSet_GoexitPropagatesToWaiters(t *testing.T) {
	const waiters = 5
	for _, factory := range flightCacheFactories() {
		for _, operation := range getOrSetOperations() {
			t.Run(factory.name+"/"+operation.name, func(t *testing.T) {
				c := factory.new()
				entered := make(chan struct{})
				release := make(chan struct{})
				done := make(chan struct{}, waiters+1)
				returned := make(chan struct{}, waiters+1)
				var enteredOnce sync.Once
				var loaderCalls atomic.Int32
				load := func() (int, error) {
					loaderCalls.Add(1)
					enteredOnce.Do(func() { close(entered) })
					<-release
					runtime.Goexit()
					return 99, nil
				}

				go func() {
					defer func() { done <- struct{}{} }()
					_, _ = operation.call(c, load)
					returned <- struct{}{}
				}()
				<-entered
				for i := 0; i < waiters; i++ {
					go func() {
						defer func() { done <- struct{}{} }()
						_, _ = operation.call(c, load)
						returned <- struct{}{}
					}()
				}
				if !waitForFlightWaiters(waiters) {
					close(release)
					for i := 0; i < waiters+1; i++ {
						<-done
					}
					t.Fatal("waiters did not join the in-flight loader")
				}
				close(release)
				for i := 0; i < waiters+1; i++ {
					select {
					case <-done:
					case <-time.After(time.Second):
						t.Fatal("loader or waiter did not exit")
					}
				}
				if got := loaderCalls.Load(); got != 1 {
					t.Fatalf("loader calls = %d, want 1", got)
				}
				if got := len(returned); got != 0 {
					t.Fatalf("%d callers returned normally; want all to exit through Goexit", got)
				}
				if _, ok := c.Get("shared"); ok {
					t.Fatal("Goexit loader result was cached")
				}
				fresh := make(chan flightOutcome, 1)
				go func() {
					fresh <- captureFlightOutcome(func() (int, error) {
						return operation.call(c, func() (int, error) { return 42, nil })
					})
				}()
				select {
				case outcome := <-fresh:
					if !outcome.returned || outcome.value != 42 || outcome.err != nil || outcome.panicValue != nil {
						t.Fatalf("subsequent GetOrSet outcome = %+v, want (42, nil)", outcome)
					}
				case <-time.After(time.Second):
					t.Fatal("subsequent GetOrSet did not return after Goexit")
				}
			})
		}
	}
}

func TestGetOrSet_CoalescedLoaderErrorPropagatesToWaiters(t *testing.T) {
	wantErr := errors.New("loader failed")
	const waiters = 5
	for _, factory := range flightCacheFactories() {
		for _, operation := range getOrSetOperations() {
			t.Run(factory.name+"/"+operation.name, func(t *testing.T) {
				c := factory.new()
				entered := make(chan struct{})
				release := make(chan struct{})
				var enteredOnce sync.Once
				var loaderCalls atomic.Int32
				load := func() (int, error) {
					loaderCalls.Add(1)
					enteredOnce.Do(func() { close(entered) })
					<-release
					return 0, wantErr
				}

				leader := make(chan flightOutcome, 1)
				go func() {
					leader <- captureFlightOutcome(func() (int, error) {
						return operation.call(c, load)
					})
				}()
				<-entered
				followers := make(chan flightOutcome, waiters)
				for i := 0; i < waiters; i++ {
					go func() {
						followers <- captureFlightOutcome(func() (int, error) {
							return operation.call(c, load)
						})
					}()
				}
				if !waitForFlightWaiters(waiters) {
					close(release)
					<-leader
					for i := 0; i < waiters; i++ {
						<-followers
					}
					t.Fatal("waiters did not join the in-flight loader")
				}
				close(release)

				outcomes := make([]flightOutcome, 0, waiters+1)
				outcomes = append(outcomes, <-leader)
				for i := 0; i < waiters; i++ {
					outcomes = append(outcomes, <-followers)
				}
				if got := loaderCalls.Load(); got != 1 {
					t.Fatalf("loader calls = %d, want 1", got)
				}
				for i, outcome := range outcomes {
					if outcome.panicValue != nil || !outcome.returned || outcome.value != 0 || !errors.Is(outcome.err, wantErr) {
						t.Errorf("caller %d got %+v, want (0, wrapped loader error)", i, outcome)
					}
				}
				if _, ok := c.Get("shared"); ok {
					t.Fatal("loader error result was cached")
				}
			})
		}
	}
}

// TestGetOrSet_RecoveredPanicValue pins what the docs promise to a caller that
// recovers from a loader panic, using only what is visible outside the package.
func TestGetOrSet_RecoveredPanicValue(t *testing.T) {
	sentinel := errors.New("sentinel")
	recovered := func(value any) (r any) {
		defer func() { r = recover() }()
		_, _ = NewLRU[string, int](10).GetOrSet("key", func() (int, error) { panic(value) })
		return nil
	}

	r := recovered(sentinel)
	err, ok := r.(error)
	if !ok {
		t.Fatalf("recovered %T, want an error", r)
	}
	if err == sentinel {
		t.Error("recovered the original error itself, but the docs say it is wrapped")
	}
	if !errors.Is(err, sentinel) {
		t.Errorf("errors.Is does not find the original error in %v", err)
	}

	r = recovered("plain string")
	err, ok = r.(error)
	if !ok {
		t.Fatalf("recovered %T, want an error", r)
	}
	if msg := err.Error(); !strings.HasPrefix(msg, "plain string\n") || !strings.Contains(msg, "TestGetOrSet_RecoveredPanicValue") {
		t.Errorf("message does not include the original value and stack:\n%s", msg)
	}
}
