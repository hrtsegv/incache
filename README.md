<h1 align="center">
  <img src="assets/incache-sharded-cache-banner.png" alt="incache: fast, bounded caching for Go, with LRU, LFU, manual expiration, thread safety, sharding, generics, and zero dependencies" width="100%">
</h1>

<p align="center">
  <a href="https://github.com/hrtsegv/incache/actions/workflows/ci.yaml"><img src="https://github.com/hrtsegv/incache/actions/workflows/ci.yaml/badge.svg?branch=main" alt="Go Test and lint"></a>
  <a href="https://pkg.go.dev/github.com/hrtsegv/incache"><img src="https://pkg.go.dev/badge/github.com/hrtsegv/incache.svg" alt="Go Reference"></a>
  <a href="https://github.com/hrtsegv/incache/blob/main/LICENSE"><img src="https://img.shields.io/github/license/hrtsegv/incache" alt="MIT License"></a>
  <img src="https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go" alt="Go 1.25 or newer">
</p>

<p align="center">
  A generic, thread-safe cache for Go services: choose LRU, LFU, manual expiration, or explicitly turn caching off.
</p>

## Features

- **Multiple eviction policies**: LRU (Least Recently Used), LFU (Least Frequently Used), and Manual (no automatic eviction policy)
- **Explicit cache disabling**: `NoopCache` preserves the cache API and coalesces concurrent `GetOrSet` loads without storing values
- **O(1) operations**: Both LRU and LFU implementations provide constant-time Get, Set, and Delete operations
- **Sharded for scale**: Larger caches are internally split into shards, each with its own lock, to reduce contention under concurrent access
- **Thread-safe**: All cache types are safe for concurrent use
- **TTL support**: Optional expiration time for cache entries
- **Cache-stampede protection**: `GetOrSet`/`GetOrSetWithTimeout` coalesce concurrent misses on the same key into a single compute call
- **Generic types**: Full support for Go generics
- **Zero dependencies**: Only uses Go standard library

## Installation

```bash
go get github.com/hrtsegv/incache
```

Requires Go 1.25 or later (the module pins `go 1.25.5`) - sharding uses `hash/maphash.Comparable`, added to the standard library in Go 1.24.

## Cache types

| Type | Eviction Policy | Use Case |
|------|-----------------|----------|
| `LRUCache` | Least Recently Used | General purpose caching where recent items are more likely to be accessed again |
| `LFUCache` | Least Frequently Used | Caching where frequently accessed items should be retained |
| `MCache` | Manual/Random | Simple caching with background expiration cleanup |
| `NoopCache` | None | Explicitly disable storage while retaining the cache API and `GetOrSet` load coalescing |

## Quick start

```go
package main

import (
	"fmt"

	"github.com/hrtsegv/incache"
)

func main() {
	cache := incache.NewLRU[string, string](10_000)
	cache.Set("user:42", "Ada")
	if user, ok := cache.Get("user:42"); ok {
		fmt.Printf("Hello, %s\n", user)
	}
}
```

## LFU cache

```go
package main

import (
	"fmt"

	"github.com/hrtsegv/incache"
)

func main() {
	// Create LFU cache - items accessed less frequently are evicted first
	cache := incache.NewLFU[string, string](3)

	cache.Set("a", "value-a")
	cache.Set("b", "value-b")
	cache.Set("c", "value-c")

	// Access "a" multiple times to increase its frequency
	cache.Get("a")
	cache.Get("a")
	cache.Get("a")

	// Access "b" once
	cache.Get("b")

	// Adding "d" will evict "c" (lowest frequency)
	cache.Set("d", "value-d")

	// "a" and "b" are still present, "c" was evicted
	fmt.Println(cache.Keys()) // Will contain "a", "b", "d"
}
```

## Manual cache with background expiration

```go
package main

import (
	"time"

	"github.com/hrtsegv/incache"
)

func main() {
	// Create cache with background expiration check every 100ms
	cache := incache.NewManual[string, string](100, time.Millisecond*100)
	defer cache.Close() // Important: stop the background goroutine

	cache.SetWithTimeout("temp", "data", time.Second*5)

	// The background goroutine will automatically remove expired items
}
```

## Cache-stampede protection

`GetOrSet` and `GetOrSetWithTimeout` return the cached value if present, or compute and store it otherwise. Concurrent callers that miss on the same key are coalesced onto a single call to the compute function, so a hot key expiring doesn't trigger a stampede of duplicate (often expensive) work like a database query or an upstream API call:

If a key is written or deleted while its loader is running, the loader's result
goes to the callers already waiting for it but is not cached. Updating your
database and then calling `Delete(key)` is therefore safe: a load that read the
old value cannot put it back, and later callers load again.

If the loader panics, the leader and every caller coalesced on that key panic
too, and nothing is cached. They panic with an error that wraps the original
value, not with the value itself. If the loader panicked with an error, use
`errors.Is` or `errors.As` on what you recover, since `==` will not match. Any
other value appears only in the error's message, along with the original stack.

```go
package main

import (
	"fmt"
	"time"

	"github.com/hrtsegv/incache"
)

func main() {
	cache := incache.NewLRU[string, string](1000)

	loadUser := func() (string, error) {
		// An expensive lookup - a DB query, an API call, etc. Only one
		// goroutine will run this per missing key, even under a burst of
		// concurrent requests for the same key.
		return "user data", nil
	}

	value, err := cache.GetOrSetWithTimeout("user:42", loadUser, time.Minute)
	if err != nil {
		// The error is returned to every waiting caller; nothing is cached.
		panic(err)
	}
	fmt.Println(value)
}
```

## Using the cache interface

All cache types implement the `Cache` interface, allowing you to write polymorphic code:

```go
package main

import (
	"github.com/hrtsegv/incache"
)

func processWithCache(cache incache.Cache[string, int]) {
	cache.Set("key", 42)
	if v, ok := cache.Get("key"); ok {
		println(v)
	}
}

func main() {
	// Can use any cache type
	lru := incache.NewLRU[string, int](100)
	lfu := incache.NewLFU[string, int](100)

	processWithCache(lru)
	processWithCache(lfu)
}
```

## API reference

All cache types provide the following methods:

| Method | Description |
|--------|-------------|
| `Get(key)` | Returns value and boolean indicating if found (excludes expired) |
| `Peek(key)` | Returns value and boolean without updating recency or frequency |
| `Contains(key)` | Reports whether key is present and not expired without updating recency or frequency |
| `Set(key, value)` | Adds or updates a key-value pair |
| `SetWithTimeout(key, value, duration)` | Adds with expiration time (see [Timeouts](#timeouts) for zero and negative values) |
| `Delete(key)` | Removes a key-value pair |
| `NotFoundSet(key, value)` | Sets only if key doesn't exist or is expired |
| `NotFoundSetWithTimeout(key, value, duration)` | Same as above with expiration |
| `GetOrSet(key, fn)` | Returns the cached value, or calls `fn`, stores, and returns its result; concurrent misses on the same key are coalesced into one `fn` call |
| `GetOrSetWithTimeout(key, fn, duration)` | Same as above, stored with an expiration time |
| `GetAll()` | Returns all non-expired key-value pairs |
| `Keys()` | Returns all non-expired keys |
| `Purge()` | Removes all entries (cache remains usable) |
| `Count()` | Returns count of non-expired entries |
| `Len()` | Returns total count (including expired) |
| `Stats()` | Returns a cumulative snapshot (summed across shards, not atomic across shards) of `Hits`, `Misses` (counted by `Get` and `GetOrSet`/`GetOrSetWithTimeout` entry lookups, including expired entries; `Peek`/`Contains` do not count), and capacity `Evictions` (expirations excluded; `Purge` does not reset; size-0 and no-op caches always report zeros) |
| `Stats.HitRate()` | Returns `Hits / (Hits + Misses)` as a `float64`, or 0 if there have been no lookups; it follows the `Stats` counting rules, so `Peek` and `Contains` are not lookups and size-0 and no-op caches always report 0 |

Additional methods for `MCache`:
| Method | Description |
|--------|-------------|
| `Close()` | Stops background goroutine and clears cache |

### Timeouts

The same rules apply to `SetWithTimeout`, `NotFoundSetWithTimeout` and `GetOrSetWithTimeout`:

- **Positive**: the entry expires after that long. Durations past what can be represented (about 235 years), such as `math.MaxInt64`, mean it never expires.
- **Zero**: the entry never expires.
- **Negative**: the entry has already expired, so it is not stored. This is what `time.Until` returns for a past deadline. `SetWithTimeout` also removes any existing entry for the key, `NotFoundSetWithTimeout` returns `false`, and `GetOrSetWithTimeout` returns the loaded value without caching it.

### Zero size

Passing `size == 0` to `NewLRU`, `NewLFU`, or `NewManual` creates a cache that stores nothing (it does **not** mean unlimited capacity):

- `Set` and `SetWithTimeout` are no-ops, and `Get` always returns `(zero, false)`.
- `NotFoundSet` and `NotFoundSetWithTimeout` store nothing and return `false`.
- `GetOrSet` and `GetOrSetWithTimeout` still run and coalesce the loader function, but nothing is cached.
- `NewManual(0, interval)` starts no background sweeper goroutine.
- `Stats()` always reports all zeros (`Hits=0, Misses=0, Evictions=0`).

### NaN keys

A floating-point NaN is not equal to itself, so an entry stored under one could never be found or removed. Caches therefore never store NaN keys, or arrays, structs and interfaces that contain one:

- `Set` and `SetWithTimeout` are no-ops, and `Get` always returns `(zero, false)`.
- `NotFoundSet` and `NotFoundSetWithTimeout` store nothing and return `false`.
- `GetOrSet` and `GetOrSetWithTimeout` run the loader on every call, without coalescing or caching.

## No-op cache

Use `NewNoop` when you want to explicitly disable caching while keeping code
working against the same `Cache` interface—for example, when a configuration
switch should turn caching off without changing the cache implementation. It
behaves identically to `NewLRU(0)`, which is useful when an existing cache
constructor already accepts a zero size.

`GetOrSet` and `GetOrSetWithTimeout` still run their loader and coalesce
concurrent calls for the same key; sequential calls run the loader each time,
and no result is stored. The timeout is ignored. This means switching between
`NoopCache` and a size-0 cache does not change the load placed on a backend.

`NoopCache`'s zero value is usable. Use the pointer returned by `NewNoop`;
because the cache contains a mutex through its flight group, do not copy it
after first use. Unlike `MCache`, `NoopCache` has no background goroutine and
does not need `Close`.

## Performance

- **LRU Cache**: O(1) for Get, Set, Delete, using a hashmap plus an intrusive doubly linked list
- **LFU Cache**: O(1) for Get, Set, Delete, using intrusive frequency buckets
- **MCache**: O(1) for Get, Set, Delete, including eviction when the cache is full

Entries are stored as list nodes directly rather than boxed inside `container/list` elements, so a cache hit costs no allocation and no type assertion on any of the three policies.

When `MCache` is full it makes room by sampling a small, fixed number of entries and dropping an expired one if the sample turns one up, falling back to an arbitrary entry otherwise. Sampling is what keeps eviction O(1). The sample is only roughly random: Go starts a map range at a random position but then visits neighboring entries in order. A live entry can therefore be evicted while expired ones remain, mostly when few of them are left.

`LRUCache` and `LFUCache` take the same kind of sample before applying their policy, so an expired entry is usually evicted ahead of a live one. Without this, an LFU entry that was popular before it expired would never be evicted. The sample is skipped when no entry in the shard has a TTL, and entries whose TTL has not lapsed are evicted in normal policy order.

### Sharding

Caches at or above a size threshold (1024 entries) are internally split into shards - each with its own lock and eviction state - selected by hashing the key with `hash/maphash.Comparable`. This is transparent: construction, method signatures and return values are unchanged. Smaller caches keep exactly one shard, which is identical to the single-lock behavior below the threshold: one lock, one eviction list, strictly global LRU/LFU order.

For larger caches, this trades strictly-global eviction order for one lock per shard: `GetAll`, `Keys`, `Count` and `Purge` lock one shard at a time rather than the whole cache, and eviction becomes per-shard (approximating, but not guaranteeing, a single global order).

Per-shard eviction also means a sharded cache can start evicting slightly before it holds `size` entries, because keys never hash perfectly evenly and one shard can fill up while another still has room. Every shard is sized for at least 128 entries to keep this small: inserting exactly `size` distinct keys keeps more than 96% of them on average. If you need every slot used, stay below the threshold.

Measured on an 11th Gen i7-11850H (`GOMAXPROCS=16`), parallel `Get`/`Set` against a 1,000,000-entry cache (`go test -bench Parallel_Large`, see [benchmark_test.go](benchmark_test.go)):

| Operation | Single lock | Sharded | Speedup |
|-----------|------------:|--------:|--------:|
| LRU Set   | 455.9 ns/op | 122.8 ns/op | 3.7x |
| LRU Get   | 512.7 ns/op |  97.1 ns/op | 5.3x |
| LFU Set   | 640.9 ns/op | 173.6 ns/op | 3.7x |
| LFU Get   | 671.9 ns/op | 140.3 ns/op | 4.8x |
| MCache Set| 526.9 ns/op | 107.8 ns/op | 4.9x |
| MCache Get| 445.1 ns/op |  59.5 ns/op | 7.5x |

Both columns come from the same code, with `shardingThreshold` raised past the cache size to produce the single-lock column, and the two runs interleaved so they see the same thermal state. Absolute figures on a laptop move around a lot between runs - the ratios are the stable part.

Actual gains depend on your workload's key distribution, `GOMAXPROCS`, and how contended the cache actually is - run `make bench` (or `go test -bench=. -benchmem ./...`) on your own hardware for numbers that matter to your use case.

## Thread safety

All cache implementations use `sync.Mutex` (per-shard, see Sharding above) for thread safety.

## Contributing

Contributions are welcome! If you find any bugs or have suggestions for improvements, please open an issue or submit a pull request on GitHub.
