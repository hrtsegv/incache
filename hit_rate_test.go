package incache

import (
	"math"
	"testing"
)

func TestStats_HitRate(t *testing.T) {
	tests := []struct {
		name  string
		stats Stats
		want  float64
	}{
		{name: "no lookups", want: 0},
		{name: "hits and misses", stats: Stats{Hits: 3, Misses: 1}, want: 0.75},
		{name: "only hits", stats: Stats{Hits: 4}, want: 1},
		{name: "only misses", stats: Stats{Misses: 4}, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.stats.HitRate()
			if got != tt.want {
				t.Errorf("HitRate() = %v, want %v", got, tt.want)
			}
			if tt.name == "no lookups" && math.IsNaN(got) {
				t.Error("HitRate() is NaN with no lookups")
			}
		})
	}
}

func TestStats_HitRate_SizeZeroCache(t *testing.T) {
	c := NewLRU[string, int](0)
	c.Get("missing")
	c.Get("missing-again")

	if got := c.Stats().HitRate(); got != 0 {
		t.Errorf("size-0 HitRate() = %v, want 0", got)
	}
}

func TestStats_HitRate_CacheLookups(t *testing.T) {
	c := NewLRU[string, int](2)
	c.Set("present", 1)

	c.Get("present")
	c.Get("missing")
	c.Get("present")
	c.Get("missing-again")

	if got := c.Stats().HitRate(); got != 0.5 {
		t.Errorf("HitRate() = %v, want 0.5", got)
	}
}
