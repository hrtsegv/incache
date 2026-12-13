package incache

import (
	"errors"
	"testing"
	"time"
)

func TestNoopCache_Methods(t *testing.T) {
	c := NewNoop[string, int]()

	if v, ok := c.Get("key"); v != 0 || ok {
		t.Errorf("Get() = (%d, %v), want (0, false)", v, ok)
	}
	if v, ok := c.Peek("key"); v != 0 || ok {
		t.Errorf("Peek() = (%d, %v), want (0, false)", v, ok)
	}
	if c.Contains("key") {
		t.Error("Contains() = true, want false")
	}

	c.Set("key", 1)
	c.SetWithTimeout("key", 2, time.Minute)
	c.Delete("key")
	c.Purge()
	if c.NotFoundSet("key", 1) {
		t.Error("NotFoundSet() = true, want false")
	}
	if c.NotFoundSetWithTimeout("key", 1, time.Minute) {
		t.Error("NotFoundSetWithTimeout() = true, want false")
	}

	if got := c.Len(); got != 0 {
		t.Errorf("Len() = %d, want 0", got)
	}
	if got := c.Count(); got != 0 {
		t.Errorf("Count() = %d, want 0", got)
	}
	if got := c.Keys(); got == nil || len(got) != 0 {
		t.Errorf("Keys() = %#v, want non-nil empty slice", got)
	}
	if got := c.GetAll(); got == nil || len(got) != 0 {
		t.Errorf("GetAll() = %#v, want non-nil empty map", got)
	}
	if got := c.Stats(); got != (Stats{}) {
		t.Errorf("Stats() = %+v, want zero Stats", got)
	}

	calls := 0
	for i := 1; i <= 2; i++ {
		got, err := c.GetOrSet("key", func() (int, error) {
			calls++
			return i, nil
		})
		if err != nil || got != i {
			t.Errorf("GetOrSet() = (%d, %v), want (%d, nil)", got, err, i)
		}
	}
	if calls != 2 {
		t.Errorf("GetOrSet loader calls = %d, want 2", calls)
	}

	calls = 0
	got, err := c.GetOrSetWithTimeout("ttl", func() (int, error) {
		calls++
		return 3, nil
	}, time.Minute)
	if err != nil || got != 3 || calls != 1 {
		t.Errorf("GetOrSetWithTimeout() = (%d, %v), calls = %d; want (3, nil), 1", got, err, calls)
	}

	sentinel := errors.New("load failed")
	if _, err := c.GetOrSet("error", func() (int, error) { return 0, sentinel }); !errors.Is(err, sentinel) {
		t.Errorf("GetOrSet error = %v, want %v", err, sentinel)
	}
}

func TestNoopCache_ZeroValue(t *testing.T) {
	var c NoopCache[string, int]

	if v, ok := c.Get("key"); v != 0 || ok {
		t.Errorf("Get() = (%d, %v), want (0, false)", v, ok)
	}
	got, err := c.GetOrSet("key", func() (int, error) { return 42, nil })
	if err != nil || got != 42 {
		t.Errorf("GetOrSet() = (%d, %v), want (42, nil)", got, err)
	}
	if got := c.GetAll(); got == nil || len(got) != 0 {
		t.Errorf("GetAll() = %#v, want non-nil empty map", got)
	}
}

var (
	noOpAllocValue int
	noOpAllocBool  bool
	noOpAllocStats Stats
)

func TestNoopCache_ZeroAllocations(t *testing.T) {
	c := NewNoop[int, int]()
	tests := []struct {
		name string
		fn   func()
	}{
		{"Get", func() { noOpAllocValue, noOpAllocBool = c.Get(1) }},
		{"Peek", func() { noOpAllocValue, noOpAllocBool = c.Peek(1) }},
		{"Contains", func() { noOpAllocBool = c.Contains(1) }},
		{"Set", func() { c.Set(1, 1) }},
		{"SetWithTimeout", func() { c.SetWithTimeout(1, 1, time.Second) }},
		{"Delete", func() { c.Delete(1) }},
		{"NotFoundSet", func() { noOpAllocBool = c.NotFoundSet(1, 1) }},
		{"NotFoundSetWithTimeout", func() { noOpAllocBool = c.NotFoundSetWithTimeout(1, 1, time.Second) }},
		{"Purge", c.Purge},
		{"Count", func() { noOpAllocValue = c.Count() }},
		{"Len", func() { noOpAllocValue = c.Len() }},
		{"Stats", func() { noOpAllocStats = c.Stats() }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := testing.AllocsPerRun(1000, tt.fn); got != 0 {
				t.Errorf("AllocsPerRun() = %v, want 0", got)
			}
		})
	}
}
