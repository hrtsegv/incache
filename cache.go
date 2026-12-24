package incache

import "time"

// Stats holds cumulative cache operation counters.
//
// Hits and Misses are counted by Get and by the entry lookup of GetOrSet and
// GetOrSetWithTimeout (an expired entry found by Get counts as a miss). Peek
// and Contains do not affect Stats. Evictions counts capacity evictions only;
// expirations are not counted. Counters are cumulative and are not reset by
// Purge. Size-0 caches always report all zeros.
type Stats struct {
	Hits      uint64
	Misses    uint64
	Evictions uint64
}

// HitRate returns the fraction of lookups that were hits. It follows the Stats
// counting rules: Peek and Contains are not lookups. It returns 0 if there
// have been no lookups; size-0 and no-op caches therefore always report 0.
func (s Stats) HitRate() float64 {
	lookups := float64(s.Hits) + float64(s.Misses)
	if lookups == 0 {
		return 0
	}
	return float64(s.Hits) / lookups
}

// Cache is the common interface implemented by all cache types.
// It provides a unified API for cache operations regardless of the underlying eviction policy.
type Cache[K comparable, V any] interface {
	// Get retrieves the value associated with the given key from the cache.
	// If the key is not found or has expired, it returns (zero value of V, false).
	// Otherwise, it returns (value, true).
	Get(k K) (V, bool)

	// Peek retrieves the value associated with the given key without updating
	// its recency or access frequency. If the key is not found or has expired,
	// it returns (zero value of V, false).
	Peek(k K) (V, bool)

	// Contains reports whether the given key is present and not expired in the
	// cache without updating its recency or access frequency.
	Contains(k K) bool

	// Set adds or updates a key-value pair in the cache without setting an expiration time.
	Set(k K, v V)

	// SetWithTimeout adds or updates a key-value pair in the cache with an expiration time.
	// A zero timeout means the entry never expires. A negative one means it
	// already has, as time.Until returns for a past deadline: nothing is
	// stored, and any existing entry for the key is removed.
	SetWithTimeout(k K, v V, timeout time.Duration)

	// Delete removes the key-value pair associated with the given key from the cache.
	Delete(k K)

	// NotFoundSet adds a key-value pair to the cache only if the key does not exist or is expired.
	// It returns true if the key was added to the cache, otherwise false.
	NotFoundSet(k K, v V) bool

	// NotFoundSetWithTimeout adds a key-value pair with an expiration time only if the key does not exist or is expired.
	// It returns true if the key was added to the cache, otherwise false.
	// With a negative timeout nothing is added, so it returns false.
	NotFoundSetWithTimeout(k K, v V, timeout time.Duration) bool

	// GetOrSet returns the existing value for k if present and not expired.
	// Otherwise it calls fn to compute a value, stores the result without
	// an expiration time, and returns it. Concurrent GetOrSet calls for the
	// same missing key are coalesced into one call to fn; an error from fn
	// is returned to every waiter and nothing is cached.
	//
	// If k is written or deleted (Set, NotFoundSet, Delete, Purge) while fn
	// runs, fn's result may already be outdated: callers waiting for it
	// still receive it, but it is not cached. After a Delete or Purge, new
	// callers run their own fn rather than wait for the outdated one, so two
	// can briefly run at once for the same key.
	//
	// If fn panics, the leader and every coalesced caller panic too, and
	// nothing is cached. They panic with an error that wraps the original
	// value, not with the value itself, so comparing a recovered value to
	// the original with == does not work. If the original value was an
	// error, errors.Is and errors.As find it. Any other value appears only
	// in the error's message, which also includes the original stack.
	GetOrSet(k K, fn func() (V, error)) (V, error)

	// GetOrSetWithTimeout is GetOrSet, but stores a successful result with
	// an expiration time. With a negative timeout, the result is returned
	// but not cached. A panic in fn is handled as in GetOrSet.
	GetOrSetWithTimeout(k K, fn func() (V, error), timeout time.Duration) (V, error)

	// GetAll retrieves all non-expired key-value pairs from the cache.
	GetAll() map[K]V

	// Keys returns a slice of all non-expired keys currently stored in the cache.
	Keys() []K

	// Purge removes all key-value pairs from the cache.
	// The cache can still be used after calling Purge.
	Purge()

	// Count returns the number of non-expired key-value pairs currently stored in the cache.
	Count() int

	// Len returns the total number of elements in the cache (including expired ones).
	Len() int

	// Stats returns a snapshot of the cache's cumulative hit, miss, and capacity
	// eviction counters summed across shards. The snapshot is not atomic across
	// shards under concurrent writes. Size-0 caches always report all zeros;
	// Purge does not reset counters.
	Stats() Stats
}

// Compile-time checks to ensure all cache types implement the Cache interface
var (
	_ Cache[string, any] = (*LFUCache[string, any])(nil)
	_ Cache[string, any] = (*LRUCache[string, any])(nil)
	_ Cache[string, any] = (*MCache[string, any])(nil)
	_ Cache[string, any] = (*NoopCache[string, any])(nil)
)
