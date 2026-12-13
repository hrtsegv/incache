package incache

import (
	"errors"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
)

// LFU Benchmarks

func BenchmarkLFU_Set(b *testing.B) {
	cache := NewLFU[int, int](10000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Set(i%10000, i)
	}
}

func BenchmarkLFU_Get(b *testing.B) {
	cache := NewLFU[int, int](10000)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Get(i % 10000)
	}
}

func BenchmarkLFU_SetGet(b *testing.B) {
	cache := NewLFU[int, int](10000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			cache.Set(i%10000, i)
		} else {
			cache.Get(i % 10000)
		}
	}
}

func BenchmarkLFU_Delete(b *testing.B) {
	cache := NewLFU[int, int](10000)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Delete(i % 10000)
		cache.Set(i%10000, i) // Re-add to keep cache populated
	}
}

// LRU Benchmarks

func BenchmarkLRU_Set(b *testing.B) {
	cache := NewLRU[int, int](10000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Set(i%10000, i)
	}
}

func BenchmarkLRU_Get(b *testing.B) {
	cache := NewLRU[int, int](10000)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Get(i % 10000)
	}
}

func BenchmarkLRU_SetGet(b *testing.B) {
	cache := NewLRU[int, int](10000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			cache.Set(i%10000, i)
		} else {
			cache.Get(i % 10000)
		}
	}
}

func BenchmarkLRU_Delete(b *testing.B) {
	cache := NewLRU[int, int](10000)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Delete(i % 10000)
		cache.Set(i%10000, i) // Re-add to keep cache populated
	}
}

// MCache Benchmarks

func BenchmarkMCache_Set(b *testing.B) {
	cache := NewManual[int, int](10000, 0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Set(i%10000, i)
	}
}

func BenchmarkMCache_Get(b *testing.B) {
	cache := NewManual[int, int](10000, 0)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Get(i % 10000)
	}
}

func BenchmarkMCache_SetGet(b *testing.B) {
	cache := NewManual[int, int](10000, 0)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if i%2 == 0 {
			cache.Set(i%10000, i)
		} else {
			cache.Get(i % 10000)
		}
	}
}

func BenchmarkMCache_Delete(b *testing.B) {
	cache := NewManual[int, int](10000, 0)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Delete(i % 10000)
		cache.Set(i%10000, i) // Re-add to keep cache populated
	}
}

// String key benchmarks (more realistic)

func BenchmarkLFU_StringKey_Set(b *testing.B) {
	cache := NewLFU[string, string](10000)
	keys := make([]string, 10000)
	for i := 0; i < 10000; i++ {
		keys[i] = "key-" + strconv.Itoa(i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Set(keys[i%10000], keys[i%10000])
	}
}

func BenchmarkLFU_StringKey_Get(b *testing.B) {
	cache := NewLFU[string, string](10000)
	keys := make([]string, 10000)
	for i := 0; i < 10000; i++ {
		keys[i] = "key-" + strconv.Itoa(i)
		cache.Set(keys[i], keys[i])
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Get(keys[i%10000])
	}
}

func BenchmarkLRU_StringKey_Set(b *testing.B) {
	cache := NewLRU[string, string](10000)
	keys := make([]string, 10000)
	for i := 0; i < 10000; i++ {
		keys[i] = "key-" + strconv.Itoa(i)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Set(keys[i%10000], keys[i%10000])
	}
}

func BenchmarkLRU_StringKey_Get(b *testing.B) {
	cache := NewLRU[string, string](10000)
	keys := make([]string, 10000)
	for i := 0; i < 10000; i++ {
		keys[i] = "key-" + strconv.Itoa(i)
		cache.Set(keys[i], keys[i])
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cache.Get(keys[i%10000])
	}
}

// Parallel benchmarks

func BenchmarkLFU_Parallel_Set(b *testing.B) {
	cache := NewLFU[int, int](10000)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Set(i%10000, i)
			i++
		}
	})
}

func BenchmarkLFU_Parallel_Get(b *testing.B) {
	cache := NewLFU[int, int](10000)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Get(i % 10000)
			i++
		}
	})
}

func BenchmarkLRU_Parallel_Set(b *testing.B) {
	cache := NewLRU[int, int](10000)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Set(i%10000, i)
			i++
		}
	})
}

func BenchmarkLRU_Parallel_Get(b *testing.B) {
	cache := NewLRU[int, int](10000)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Get(i % 10000)
			i++
		}
	})
}

func BenchmarkMCache_Parallel_Set(b *testing.B) {
	cache := NewManual[int, int](10000, 0)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Set(i%10000, i)
			i++
		}
	})
}

func BenchmarkMCache_Parallel_Get(b *testing.B) {
	cache := NewManual[int, int](10000, 0)
	for i := 0; i < 10000; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Get(i % 10000)
			i++
		}
	})
}

// Large parallel benchmarks - big enough (see shardingThreshold) to
// exercise the sharded path with many shards under real cross-goroutine
// contention, rather than the single-shard path the 10000-sized benchmarks
// above mostly stay within on a typical multi-core machine's shard count.

const benchLargeSize = 1_000_000

func BenchmarkLFU_Parallel_Large_Set(b *testing.B) {
	cache := NewLFU[int, int](benchLargeSize)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Set(i%benchLargeSize, i)
			i++
		}
	})
}

func BenchmarkLFU_Parallel_Large_Get(b *testing.B) {
	cache := NewLFU[int, int](benchLargeSize)
	for i := 0; i < benchLargeSize; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Get(i % benchLargeSize)
			i++
		}
	})
}

func BenchmarkLRU_Parallel_Large_Set(b *testing.B) {
	cache := NewLRU[int, int](benchLargeSize)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Set(i%benchLargeSize, i)
			i++
		}
	})
}

func BenchmarkLRU_Parallel_Large_Get(b *testing.B) {
	cache := NewLRU[int, int](benchLargeSize)
	for i := 0; i < benchLargeSize; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Get(i % benchLargeSize)
			i++
		}
	})
}

func BenchmarkMCache_Parallel_Large_Set(b *testing.B) {
	cache := NewManual[int, int](benchLargeSize, 0)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Set(i%benchLargeSize, i)
			i++
		}
	})
}

func BenchmarkMCache_Parallel_Large_Get(b *testing.B) {
	cache := NewManual[int, int](benchLargeSize, 0)
	for i := 0; i < benchLargeSize; i++ {
		cache.Set(i, i)
	}
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Get(i % benchLargeSize)
			i++
		}
	})
}

// Zero-size parallel benchmarks

var noopBenchmarkCache Cache[int, int]

//go:noinline
func noopBenchmarkSetGet(cache Cache[int, int], key, value int) (int, bool) {
	cache.Set(key, value)
	return cache.Get(key)
}

func BenchmarkLRU_ZeroSize_Parallel_SetGet(b *testing.B) {
	cache := NewLRU[int, int](0)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Set(i, i)
			cache.Get(i)
			i++
		}
	})
}

func BenchmarkLFU_ZeroSize_Parallel_SetGet(b *testing.B) {
	cache := NewLFU[int, int](0)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			cache.Set(i, i)
			cache.Get(i)
			i++
		}
	})
}

func BenchmarkNoop_ZeroSize_Parallel_SetGet(b *testing.B) {
	noopBenchmarkCache = NewNoop[int, int]()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := 0
		for pb.Next() {
			if value, ok := noopBenchmarkSetGet(noopBenchmarkCache, i, i); value != 0 || ok {
				b.Fatalf("Get() = (%d, %v), want (0, false)", value, ok)
			}
			i++
		}
	})
}

func BenchmarkNoop_Parallel_GetOrSet(b *testing.B) {
	noopBenchmarkCache = NewNoop[int, int]()
	load := func() (int, error) { return 1, nil }
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = noopBenchmarkCache.GetOrSet(1, load)
		}
	})
}

var errGetOrSetBenchmark = errors.New("benchmark loader error")

func benchmarkParallelGetOrSetDistinctMiss(b *testing.B, cache Cache[int, int]) {
	workers := runtime.GOMAXPROCS(0)
	keys := make([]int, b.N*workers)
	for i := range keys {
		keys[i] = i
	}
	load := func() (int, error) { return 1, nil }
	var nextWorker atomic.Int64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		worker := int(nextWorker.Add(1) - 1)
		i := worker
		for pb.Next() {
			_, _ = cache.GetOrSet(keys[i], load)
			i += workers
		}
	})
}

func benchmarkParallelGetOrSetHotKey(b *testing.B, cache Cache[int, int]) {
	load := func() (int, error) { return 0, errGetOrSetBenchmark }
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			_, _ = cache.GetOrSet(1, load)
		}
	})
}

func BenchmarkLRU_Parallel_GetOrSetDistinctMiss(b *testing.B) {
	benchmarkParallelGetOrSetDistinctMiss(b, NewLRU[int, int](100_000))
}

func BenchmarkLFU_Parallel_GetOrSetDistinctMiss(b *testing.B) {
	benchmarkParallelGetOrSetDistinctMiss(b, NewLFU[int, int](100_000))
}

func BenchmarkMCache_Parallel_GetOrSetDistinctMiss(b *testing.B) {
	benchmarkParallelGetOrSetDistinctMiss(b, NewManual[int, int](100_000, 0))
}

func BenchmarkLRU_Parallel_GetOrSetHotKey(b *testing.B) {
	benchmarkParallelGetOrSetHotKey(b, NewLRU[int, int](100_000))
}

func BenchmarkLFU_Parallel_GetOrSetHotKey(b *testing.B) {
	benchmarkParallelGetOrSetHotKey(b, NewLFU[int, int](100_000))
}

func BenchmarkMCache_Parallel_GetOrSetHotKey(b *testing.B) {
	benchmarkParallelGetOrSetHotKey(b, NewManual[int, int](100_000, 0))
}
