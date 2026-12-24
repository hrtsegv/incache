// Package incache is a high-performance, thread-safe in-memory cache
// library for Go. It is designed to be embedded in monolith backend servers
// where a centralized cache like Redis is not needed.
//
// Three eviction policies are provided - LRUCache, LFUCache and MCache
// (manual/no eviction) - all implementing the shared Cache interface, so
// application code can depend on Cache and swap the underlying policy
// without other changes. NoopCache also implements Cache for explicitly
// disabling storage while retaining the same API. All cache types are
// generic over comparable keys and any value type, and are safe for
// concurrent use; larger caches are internally sharded to reduce lock
// contention (see the LRUCache, LFUCache and MCache doc comments for the
// tradeoffs that come with sharding).
//
// # Zero size
//
// Passing size 0 to NewLRU, NewLFU, or NewManual creates a cache that stores
// nothing; it does not mean unlimited capacity. Writes are no-ops,
// NotFoundSet/NotFoundSetWithTimeout return false, Get always misses,
// NewManual starts no background sweeper, and GetOrSet/GetOrSetWithTimeout
// still run and coalesce the loader function without caching its result.
//
// # NaN keys
//
// A floating-point NaN is not equal to itself, so an entry stored under one, or
// under an array, struct or interface containing one, could never be found or
// removed. Such keys are never stored: writes are no-ops,
// NotFoundSet/NotFoundSetWithTimeout return false, Get always misses, and
// GetOrSet/GetOrSetWithTimeout run the loader on every call without coalescing
// or caching.
//
// # No-op cache
//
// NewNoop explicitly disables caching and behaves like NewLRU(0). Its
// GetOrSet methods still coalesce concurrent loads for the same key, so
// switching between the two never changes the load on a backend.
package incache
