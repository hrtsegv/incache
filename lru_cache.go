package incache

import (
	"sync"
	"time"
)

// lruEntry is one cached item and, at the same time, a node in its shard's
// circular doubly-linked recency list. Threading the list through the entry
// itself, rather than storing the entry inside a container/list element,
// halves the per-item allocation count (one node instead of an element plus
// a separate item) and removes both the interface boxing and the type
// assertion container/list forces on every Get.
type lruEntry[K comparable, V any] struct {
	prev, next *lruEntry[K, V]
	key        K
	value      V
	expireAt   int64 // Unix nano timestamp, 0 means no expiration
}

// LRUCache implements a Least Recently Used cache with O(1) operations.
//
// Once a cache grows large enough (see numShardsFor), it is internally
// split into shards, each with its own lock and eviction list, to reduce
// lock contention under concurrent access. This means eviction order is
// only strictly global for small caches (below the sharding threshold);
// larger caches evict the least-recently-used item per shard, which
// approximates - but does not guarantee - a single global LRU order.
//
// Expired entries are evicted ahead of live ones when a small sample of the
// shard finds one, whatever their place in the LRU order.
//
// GetAll, Keys, Count and Purge each lock one shard at a time rather than
// the whole cache, so they are not an atomic snapshot under concurrent
// writes, matching the pre-sharding behavior at the single-map level.
type LRUCache[K comparable, V any] struct {
	size   int
	shards []*lruShard[K, V]
}

// lruShard is one partition of a sharded LRUCache. It holds the same
// eviction logic a non-sharded LRUCache used before sharding was
// introduced; LRUCache just routes each key to one of these by hash.
type lruShard[K comparable, V any] struct {
	mu   sync.Mutex
	size int
	m    map[K]*lruEntry[K, V]
	// head is the most recently used entry. The list is circular, so
	// head.prev is the least recently used entry - the eviction candidate -
	// and no sentinel node is needed. A nil head means the shard is empty.
	head *lruEntry[K, V]

	// ttlCount is how many entries have an expiration time. Eviction only
	// looks for expired entries when it is non-zero, so caches that never
	// use TTLs pay nothing for the search.
	ttlCount int

	hits      uint64
	misses    uint64
	evictions uint64

	flight flightGroup[K, V]
	_      cacheLinePad
}

// NewLRU creates a new LRU cache with the specified maximum size.
// It panics if size is negative.
//
// A size of 0 creates a cache that stores nothing (it does not mean unlimited):
// Set, SetWithTimeout, NotFoundSet and NotFoundSetWithTimeout are no-ops
// (NotFoundSet and NotFoundSetWithTimeout return false), Get always misses, and
// GetOrSet / GetOrSetWithTimeout still run and coalesce the loader function
// without caching its result.
func NewLRU[K comparable, V any](size int) *LRUCache[K, V] {
	if size < 0 {
		panic("incache: negative cache size")
	}
	n := numShardsFor(size)
	sizes := shardSizes(size, n)
	shards := make([]*lruShard[K, V], n)
	for i, sz := range sizes {
		shards[i] = newLRUShard[K, V](sz)
	}
	return &LRUCache[K, V]{size: size, shards: shards}
}

func newLRUShard[K comparable, V any](size int) *lruShard[K, V] {
	return &lruShard[K, V]{
		size: size,
		m:    make(map[K]*lruEntry[K, V]),
	}
}

func (c *LRUCache[K, V]) shardFor(k K) *lruShard[K, V] {
	return c.shards[shardIndexFor(k, len(c.shards))]
}

// pushFront links e into the recency list as the most recently used entry.
// It assumes s.mu is already held by the caller.
func (s *lruShard[K, V]) pushFront(e *lruEntry[K, V]) {
	if s.head == nil {
		e.prev, e.next = e, e
	} else {
		e.prev, e.next = s.head.prev, s.head
		s.head.prev.next = e
		s.head.prev = e
	}
	s.head = e
}

// unlink removes e from the recency list.
// It assumes s.mu is already held by the caller.
func (s *lruShard[K, V]) unlink(e *lruEntry[K, V]) {
	if e.next == e {
		s.head = nil
	} else {
		e.prev.next = e.next
		e.next.prev = e.prev
		if s.head == e {
			s.head = e.next
		}
	}
	e.prev, e.next = nil, nil
}

// moveToFront marks e, which must already be in the list, as the most
// recently used entry. This runs on every cache hit, so it relinks e in
// place instead of going through unlink followed by pushFront.
// It assumes s.mu is already held by the caller.
func (s *lruShard[K, V]) moveToFront(e *lruEntry[K, V]) {
	if s.head == e {
		return
	}
	// e is in the list and is not the head, so the list holds at least two
	// entries and every pointer touched below is non-nil.
	e.prev.next = e.next
	e.next.prev = e.prev

	h := s.head
	e.prev, e.next = h.prev, h
	h.prev.next = e
	h.prev = e
	s.head = e
}

// removeEntry drops e from both the map and the recency list.
// It assumes s.mu is already held by the caller.
func (s *lruShard[K, V]) removeEntry(e *lruEntry[K, V]) {
	if e.expireAt > 0 {
		s.ttlCount--
	}
	delete(s.m, e.key)
	s.unlink(e)
}

// Get retrieves the value associated with the given key from the cache.
// If the key is not found or has expired, it returns (zero value of V, false).
// Otherwise, it returns (value, true).
func (c *LRUCache[K, V]) Get(k K) (V, bool) {
	if c.size == 0 {
		var zero V
		return zero, false
	}

	return c.shardFor(k).get(k)
}

func (s *lruShard[K, V]) get(k K) (v V, b bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, ok := s.m[k]
	if !ok {
		s.misses++
		return
	}

	if e.expireAt > 0 && e.expireAt < time.Now().UnixNano() {
		s.removeEntry(e)
		s.misses++
		return
	}

	s.moveToFront(e)
	s.hits++

	return e.value, true
}

// Peek retrieves the value associated with the given key without updating its
// recency. If the key is not found or has expired, it returns (zero value of V, false).
func (c *LRUCache[K, V]) Peek(k K) (V, bool) {
	if c.size == 0 {
		var zero V
		return zero, false
	}

	return c.shardFor(k).peek(k)
}

func (s *lruShard[K, V]) peek(k K) (v V, b bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	e, ok := s.m[k]
	if !ok {
		return
	}

	if e.expireAt > 0 && e.expireAt < time.Now().UnixNano() {
		s.removeEntry(e)
		return
	}

	return e.value, true
}

// Contains reports whether the given key is present and not expired in the
// cache without updating its recency.
func (c *LRUCache[K, V]) Contains(k K) bool {
	if c.size == 0 {
		return false
	}

	_, ok := c.shardFor(k).peek(k)
	return ok
}

// GetAll retrieves all key-value pairs from the cache.
// It returns a map containing all the key-value pairs that are not expired.
func (c *LRUCache[K, V]) GetAll() map[K]V {
	m := make(map[K]V, c.Len())
	for _, s := range c.shards {
		s.getAllInto(m)
	}
	return m
}

func (s *lruShard[K, V]) getAllInto(m map[K]V) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UnixNano()
	for k, e := range s.m {
		if e.expireAt == 0 || e.expireAt >= now {
			m[k] = e.value
		}
	}
}

// Set adds the key-value pair to the cache.
func (c *LRUCache[K, V]) Set(k K, v V) {
	if c.size == 0 {
		return
	}

	c.shardFor(k).setLocked(k, v, 0)
}

// SetWithTimeout adds the key-value pair to the cache with a specified expiration time.
// A zero timeout means the entry never expires. A negative one means it already
// has: nothing is stored, and any existing entry for the key is removed.
func (c *LRUCache[K, V]) SetWithTimeout(k K, v V, t time.Duration) {
	if c.size == 0 {
		return
	}

	c.shardFor(k).setLocked(k, v, t)
}

func (s *lruShard[K, V]) setLocked(k K, v V, exp time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.flight.forget(k)
	s.set(k, v, exp)
}

// setLoaded stores a value loaded by cl, unless the key was written or deleted
// while it was loading.
func (s *lruShard[K, V]) setLoaded(cl *call[V], k K, v V, exp time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if cl.forgotten {
		return
	}
	s.set(k, v, exp)
}

// NotFoundSet adds the key-value pair to the cache only if the key does not exist or is expired.
// It returns true if the key was added to the cache, otherwise false.
func (c *LRUCache[K, V]) NotFoundSet(k K, v V) bool {
	if c.size == 0 {
		return false
	}

	return c.shardFor(k).notFoundSet(k, v, 0)
}

// NotFoundSetWithTimeout adds the key-value pair to the cache only if the key does not exist or is expired.
// It sets an expiration time for the key-value pair.
// It returns true if the key was added to the cache, otherwise false.
// A zero timeout means the entry never expires. A negative one means it already
// has, so nothing is added and the result is false.
func (c *LRUCache[K, V]) NotFoundSetWithTimeout(k K, v V, t time.Duration) bool {
	if c.size == 0 || t < 0 {
		return false
	}

	return c.shardFor(k).notFoundSet(k, v, t)
}

func (s *lruShard[K, V]) notFoundSet(k K, v V, t time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if e, ok := s.m[k]; ok {
		// Check if existing key is expired
		if e.expireAt == 0 || e.expireAt >= time.Now().UnixNano() {
			return false
		}
		// Key exists but is expired, delete it first
		s.removeEntry(e)
	} else if unfindable(k) {
		return false
	}

	s.flight.forget(k)
	s.set(k, v, t)
	return true
}

// GetOrSet returns the existing value for k if present and not expired.
// Otherwise it calls fn to compute a value, stores the result with Set, and
// returns it. Concurrent GetOrSet calls for the same missing key are
// coalesced into one call to fn; an error from fn is returned to every waiter
// and nothing is cached. If k is written or deleted while fn runs, its result
// is returned but not cached.
func (c *LRUCache[K, V]) GetOrSet(k K, fn func() (V, error)) (V, error) {
	return c.GetOrSetWithTimeout(k, fn, 0)
}

// GetOrSetWithTimeout is GetOrSet, but stores a successful result with
// SetWithTimeout instead of Set. With a negative timeout, the result is
// returned but not cached.
func (c *LRUCache[K, V]) GetOrSetWithTimeout(k K, fn func() (V, error), timeout time.Duration) (V, error) {
	s := c.shardFor(k)
	if c.size > 0 {
		if v, ok := s.get(k); ok {
			return v, nil
		}
	}

	return s.flight.do(k, func(cl *call[V]) (V, error) {
		if c.size > 0 {
			if v, ok := s.peek(k); ok {
				return v, nil
			}
		}

		v, err := fn()
		if err != nil {
			return v, err
		}

		if c.size > 0 {
			s.setLoaded(cl, k, v, timeout)
		}
		return v, nil
	})
}

// Delete removes the key-value pair associated with the given key from the cache.
func (c *LRUCache[K, V]) Delete(k K) {
	c.shardFor(k).delete(k)
}

func (s *lruShard[K, V]) delete(k K) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.flight.forget(k)
	if e, ok := s.m[k]; ok {
		s.removeEntry(e)
	}
}

// Keys returns a slice of all keys currently stored in the cache.
// The returned slice does not include expired keys.
// The order of keys in the slice is not guaranteed.
func (c *LRUCache[K, V]) Keys() []K {
	keys := make([]K, 0, c.Len())
	for _, s := range c.shards {
		keys = s.appendKeys(keys)
	}
	return keys
}

// appendKeys appends the shard's non-expired keys to dst. Appending into
// the caller's slice avoids allocating, and then copying, a fresh slice per
// shard.
func (s *lruShard[K, V]) appendKeys(dst []K) []K {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UnixNano()
	for k, e := range s.m {
		if e.expireAt == 0 || e.expireAt >= now {
			dst = append(dst, k)
		}
	}

	return dst
}

// Purge removes all key-value pairs from the cache.
func (c *LRUCache[K, V]) Purge() {
	for _, s := range c.shards {
		s.purge()
	}
}

func (s *lruShard[K, V]) purge() {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.flight.forgetAll()
	s.m = make(map[K]*lruEntry[K, V])
	s.head = nil
	s.ttlCount = 0
}

// Count returns the number of non-expired key-value pairs currently stored in the cache.
func (c *LRUCache[K, V]) Count() int {
	count := 0
	for _, s := range c.shards {
		count += s.count()
	}
	return count
}

func (s *lruShard[K, V]) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	count := 0
	now := time.Now().UnixNano()
	for _, e := range s.m {
		if e.expireAt == 0 || e.expireAt >= now {
			count++
		}
	}

	return count
}

// Len returns the total number of elements in the cache (including expired ones).
func (c *LRUCache[K, V]) Len() int {
	n := 0
	for _, s := range c.shards {
		n += s.len()
	}
	return n
}

func (s *lruShard[K, V]) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.m)
}

// Stats returns a snapshot of the cache's cumulative hit, miss, and capacity
// eviction counters summed across shards (not atomic across shards under
// concurrent writes). Size-0 caches always report all zeros, and Purge does not
// reset counters.
func (c *LRUCache[K, V]) Stats() Stats {
	var st Stats
	for _, s := range c.shards {
		s.mu.Lock()
		st.Hits += s.hits
		st.Misses += s.misses
		st.Evictions += s.evictions
		s.mu.Unlock()
	}
	return st
}

// set assumes s.mu is already held by the caller.
func (s *lruShard[K, V]) set(k K, v V, exp time.Duration) {
	if exp < 0 {
		// Already expired: store nothing, but still replace the old value.
		if e, ok := s.m[k]; ok {
			s.removeEntry(e)
		}
		return
	}
	expireAt := expiryFor(exp)

	if e, ok := s.m[k]; ok {
		if e.expireAt > 0 {
			s.ttlCount--
		}
		if expireAt > 0 {
			s.ttlCount++
		}
		e.value = v
		e.expireAt = expireAt
		s.moveToFront(e)
		return
	}

	if unfindable(k) {
		return
	}

	if len(s.m) >= s.size {
		s.evict(1)
	}

	e := &lruEntry[K, V]{
		key:      k,
		value:    v,
		expireAt: expireAt,
	}
	s.pushFront(e)
	s.m[k] = e
	if expireAt > 0 {
		s.ttlCount++
	}
}

// evict removes i entries, taking an expired one if evictExpired finds it and
// the least recently used one otherwise.
// It assumes s.mu is already held by the caller.
func (s *lruShard[K, V]) evict(i int) {
	for j := 0; j < i; j++ {
		if s.head == nil {
			return
		}
		if s.evictExpired() {
			continue
		}
		// The list is circular, so head.prev is its tail: the least
		// recently used entry.
		s.removeEntry(s.head.prev)
		s.evictions++
	}
}

// evictExpired removes one expired entry if a small sample of the shard turns
// one up, and reports whether it did. Like MCache's evictOne it inspects a
// bounded number of entries, which keeps inserting into a full cache O(1). It
// assumes s.mu is already held by the caller.
func (s *lruShard[K, V]) evictExpired() bool {
	if s.ttlCount == 0 {
		return false
	}

	now := time.Now().UnixNano()
	sampled := 0
	for _, e := range s.m {
		if e.expireAt > 0 && e.expireAt < now {
			s.removeEntry(e)
			s.evictions++
			return true
		}
		sampled++
		if sampled >= evictSampleSize {
			break
		}
	}
	return false
}
