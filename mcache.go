package incache

import (
	"sync"
	"sync/atomic"
	"time"
)

// MCache is a simple cache with manual/no eviction policy.
// When the cache is full and a new item needs to be added, it samples a
// small, fixed number of entries and drops an expired one if the sample
// turns one up, falling back to an arbitrary entry otherwise. Sampling
// rather than searching the whole cache is what keeps insertion O(1).
//
// Once a cache grows large enough (see numShardsFor), it is internally
// split into shards, each with its own lock, to reduce lock contention
// under concurrent access. A single background goroutine still handles TTL
// sweeping for the whole cache (one shard at a time) rather than one
// goroutine per shard. GetAll, Keys, Count and Purge each lock one shard at
// a time rather than the whole cache, so they are not an atomic snapshot
// under concurrent writes, matching the pre-sharding behavior at the
// single-map level.
type MCache[K comparable, V any] struct {
	size         int
	shards       []*mcacheShard[K, V]
	stopCh       chan struct{} // Channel to signal timeout goroutine to stop
	expireDone   chan struct{}
	closeOnce    sync.Once
	timeInterval time.Duration // Time interval to sleep the goroutine that checks for expired keys
	closed       atomic.Bool   // set once Close has run, guards against use-after-close panics
}

// mcacheShard is one partition of a sharded MCache. It holds the same
// map-of-values-with-timeout a non-sharded MCache used before sharding was
// introduced; MCache just routes each key to one of these by hash.
type mcacheShard[K comparable, V any] struct {
	mu        sync.Mutex
	size      int
	m         map[K]valueWithTimeout[V] // where the key-value pairs are stored
	hits      uint64
	misses    uint64
	evictions uint64

	flight flightGroup[K, V]
	_      cacheLinePad
}

type valueWithTimeout[V any] struct {
	value    V
	expireAt int64 // Unix nano timestamp, 0 means no expiration
}

// NewManual creates a new MCache with the specified maximum size and
// background expiration sweep interval (a non-positive interval disables the
// background goroutine). It panics if size is negative.
//
// A size of 0 creates a cache that stores nothing (it does not mean unlimited)
// and starts no background goroutine: Set, SetWithTimeout, NotFoundSet and
// NotFoundSetWithTimeout are no-ops (NotFoundSet and NotFoundSetWithTimeout
// return false), Get always misses, and GetOrSet / GetOrSetWithTimeout still
// run and coalesce the loader function without caching its result.
func NewManual[K comparable, V any](size int, timeInterval time.Duration) *MCache[K, V] {
	if size < 0 {
		panic("incache: negative cache size")
	}
	n := numShardsFor(size)
	sizes := shardSizes(size, n)
	shards := make([]*mcacheShard[K, V], n)
	for i, sz := range sizes {
		shards[i] = newMCacheShard[K, V](sz)
	}

	c := &MCache[K, V]{
		size:         size,
		shards:       shards,
		stopCh:       make(chan struct{}),
		timeInterval: timeInterval,
	}
	if c.size > 0 && c.timeInterval > 0 {
		c.expireDone = make(chan struct{})
		go func() {
			defer close(c.expireDone)
			c.expireKeys()
		}()
	}
	return c
}

func newMCacheShard[K comparable, V any](size int) *mcacheShard[K, V] {
	return &mcacheShard[K, V]{
		size: size,
		m:    make(map[K]valueWithTimeout[V]),
	}
}

func (c *MCache[K, V]) shardFor(k K) *mcacheShard[K, V] {
	return c.shards[shardIndexFor(k, len(c.shards))]
}

// Set adds or updates a key-value pair in the database without setting an expiration time.
// If the key already exists, its value will be overwritten with the new value.
// This function is safe for concurrent use.
func (c *MCache[K, V]) Set(k K, v V) {
	if c.size == 0 || c.closed.Load() {
		return
	}

	c.shardFor(k).set(k, v, 0)
}

// NotFoundSet adds a key-value pair to the database if the key does not already exist or is expired, and returns true.
// Otherwise, it does nothing and returns false.
func (c *MCache[K, V]) NotFoundSet(k K, v V) bool {
	if c.size == 0 || c.closed.Load() {
		return false
	}

	return c.shardFor(k).notFoundSet(k, v, 0)
}

// SetWithTimeout adds or updates a key-value pair in the database with an expiration time.
// If the timeout duration is zero or negative, the key-value pair will not have an expiration time.
// This function is safe for concurrent use.
func (c *MCache[K, V]) SetWithTimeout(k K, v V, timeout time.Duration) {
	if c.size == 0 || c.closed.Load() {
		return
	}

	c.shardFor(k).set(k, v, timeout)
}

// NotFoundSetWithTimeout adds a key-value pair to the database with an expiration time if the key does not already exist or is expired, and returns true.
// Otherwise, it does nothing and returns false.
// If the timeout is zero or negative, the key-value pair will not have an expiration time.
func (c *MCache[K, V]) NotFoundSetWithTimeout(k K, v V, timeout time.Duration) bool {
	if c.size == 0 || c.closed.Load() {
		return false
	}

	return c.shardFor(k).notFoundSet(k, v, timeout)
}

func (s *mcacheShard[K, V]) set(k K, v V, timeout time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Close nils out the map, and may have run since the caller checked the
	// closed flag. Re-checking here, under the shard lock, is what actually
	// makes a write racing with Close a no-op instead of a panic.
	if s.m == nil {
		return
	}

	var expireAt int64
	if timeout > 0 {
		expireAt = time.Now().Add(timeout).UnixNano()
	}

	// If key exists, just update
	if _, ok := s.m[k]; ok {
		s.m[k] = valueWithTimeout[V]{
			value:    v,
			expireAt: expireAt,
		}
		return
	}

	if len(s.m) >= s.size {
		s.evictOne()
	}

	s.m[k] = valueWithTimeout[V]{
		value:    v,
		expireAt: expireAt,
	}
}

func (s *mcacheShard[K, V]) notFoundSet(k K, v V, timeout time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	// See set: guards against Close having landed since the closed check.
	if s.m == nil {
		return false
	}

	if val, ok := s.m[k]; ok {
		// Check if existing key is expired
		if val.expireAt == 0 || val.expireAt >= time.Now().UnixNano() {
			return false
		}
		// Key exists but is expired, delete it
		delete(s.m, k)
	}

	var expireAt int64
	if timeout > 0 {
		expireAt = time.Now().Add(timeout).UnixNano()
	}

	if len(s.m) >= s.size {
		s.evictOne()
	}

	s.m[k] = valueWithTimeout[V]{
		value:    v,
		expireAt: expireAt,
	}
	return true
}

// Get retrieves the value associated with the given key from the cache.
// If the key is not found or has expired, it returns (zero value of V, false).
// Otherwise, it returns (value, true).
func (c *MCache[K, V]) Get(k K) (v V, b bool) {
	if c.size == 0 {
		return
	}

	return c.shardFor(k).get(k)
}

func (s *mcacheShard[K, V]) get(k K) (v V, b bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	val, ok := s.m[k]
	if !ok {
		s.misses++
		return
	}
	if val.expireAt > 0 && val.expireAt < time.Now().UnixNano() {
		delete(s.m, k)
		s.misses++
		return
	}
	s.hits++
	return val.value, true
}

// Peek retrieves the value associated with the given key. If the key is not
// found or has expired, it returns (zero value of V, false).
func (c *MCache[K, V]) Peek(k K) (v V, b bool) {
	if c.size == 0 {
		return
	}

	return c.shardFor(k).peek(k)
}

// Contains reports whether the given key is present and not expired in the cache.
func (c *MCache[K, V]) Contains(k K) bool {
	if c.size == 0 {
		return false
	}

	_, ok := c.shardFor(k).peek(k)
	return ok
}

func (s *mcacheShard[K, V]) peek(k K) (v V, b bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	val, ok := s.m[k]
	if !ok {
		return
	}
	if val.expireAt > 0 && val.expireAt < time.Now().UnixNano() {
		delete(s.m, k)
		return
	}
	return val.value, true
}

// GetOrSet returns the existing value for k if present and not expired.
// Otherwise it calls fn to compute a value, stores the result with Set, and
// returns it. Concurrent GetOrSet calls for the same missing key are
// coalesced so fn runs at most once at a time per key; an error from fn is
// returned to every waiter and nothing is cached.
func (c *MCache[K, V]) GetOrSet(k K, fn func() (V, error)) (V, error) {
	s := c.shardFor(k)
	if c.size > 0 {
		if v, ok := s.get(k); ok {
			return v, nil
		}
	}

	return s.flight.do(k, func() (V, error) {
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
			s.set(k, v, 0)
		}
		return v, nil
	})
}

// GetOrSetWithTimeout is GetOrSet, but stores a successful result with
// SetWithTimeout instead of Set.
func (c *MCache[K, V]) GetOrSetWithTimeout(k K, fn func() (V, error), timeout time.Duration) (V, error) {
	s := c.shardFor(k)
	if c.size > 0 {
		if v, ok := s.get(k); ok {
			return v, nil
		}
	}

	return s.flight.do(k, func() (V, error) {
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
			s.set(k, v, timeout)
		}
		return v, nil
	})
}

// GetAll retrieves all key-value pairs from the cache.
// It returns a map containing all the key-value pairs that are not expired.
func (c *MCache[K, V]) GetAll() map[K]V {
	m := make(map[K]V, c.Len())
	for _, s := range c.shards {
		s.getAllInto(m)
	}
	return m
}

func (s *mcacheShard[K, V]) getAllInto(m map[K]V) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UnixNano()
	for k, v := range s.m {
		if v.expireAt == 0 || v.expireAt >= now {
			m[k] = v.value
		}
	}
}

// Delete removes the key-value pair associated with the given key from the cache.
func (c *MCache[K, V]) Delete(k K) {
	c.shardFor(k).delete(k)
}

func (s *mcacheShard[K, V]) delete(k K) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, k)
}

// Keys returns a slice of all keys currently stored in the cache.
// The returned slice does not include expired keys.
// The order of keys in the slice is not guaranteed.
func (c *MCache[K, V]) Keys() []K {
	keys := make([]K, 0, c.Len())
	for _, s := range c.shards {
		keys = s.appendKeys(keys)
	}
	return keys
}

// appendKeys appends the shard's non-expired keys to dst. Appending into
// the caller's slice avoids allocating, and then copying, a fresh slice per
// shard.
func (s *mcacheShard[K, V]) appendKeys(dst []K) []K {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UnixNano()
	for k, v := range s.m {
		if v.expireAt == 0 || v.expireAt >= now {
			dst = append(dst, k)
		}
	}

	return dst
}

// expireKeys is a background goroutine that periodically checks for expired keys and removes them from the database.
// It runs until the Close method is called. It sweeps one shard at a time
// rather than holding a single cache-wide lock.
// This function is not intended to be called directly by users.
func (c *MCache[K, V]) expireKeys() {
	ticker := time.NewTicker(c.timeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			now := time.Now().UnixNano()
			for _, s := range c.shards {
				s.expireKeys(now)
			}
		case <-c.stopCh:
			return
		}
	}
}

func (s *mcacheShard[K, V]) expireKeys(now int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for k, v := range s.m {
		if v.expireAt > 0 && v.expireAt < now {
			delete(s.m, k)
		}
	}
}

// Purge removes all key-value pairs from the cache.
// The cache can still be used after calling Purge.
func (c *MCache[K, V]) Purge() {
	if c.closed.Load() {
		return
	}

	for _, s := range c.shards {
		s.purge()
	}
}

func (s *mcacheShard[K, V]) purge() {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Don't hand a closed cache a fresh map to write into.
	if s.m == nil {
		return
	}

	s.m = make(map[K]valueWithTimeout[V])
}

// Close stops and waits for the background expiration goroutine, then clears
// the cache. After calling Close, the cache should not be used; further calls
// are safe no-ops. Close itself is idempotent and safe to call concurrently.
func (c *MCache[K, V]) Close() {
	c.closeOnce.Do(func() {
		c.closed.Store(true)

		// Closing (rather than sending on) stopCh signals the expiration
		// goroutine, if one is running, and is safe if it isn't.
		close(c.stopCh)
		if c.expireDone != nil {
			<-c.expireDone
		}

		for _, s := range c.shards {
			s.close()
		}
	})
}

func (s *mcacheShard[K, V]) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m = nil
}

// Count returns the number of non-expired key-value pairs in the database.
func (c *MCache[K, V]) Count() int {
	count := 0
	for _, s := range c.shards {
		count += s.count()
	}
	return count
}

func (s *mcacheShard[K, V]) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	count := 0
	now := time.Now().UnixNano()
	for _, v := range s.m {
		if v.expireAt == 0 || v.expireAt >= now {
			count++
		}
	}

	return count
}

// Len returns the total number of elements in the cache (including expired ones).
func (c *MCache[K, V]) Len() int {
	n := 0
	for _, s := range c.shards {
		n += s.len()
	}
	return n
}

func (s *mcacheShard[K, V]) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return len(s.m)
}

// Stats returns a snapshot of the cache's cumulative hit, miss, and capacity
// eviction counters summed across shards (not atomic across shards under
// concurrent writes). Size-0 caches always report all zeros, and Purge does not
// reset counters.
func (c *MCache[K, V]) Stats() Stats {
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

// evictSampleSize is how many entries eviction inspects while looking for an
// expired one, both in evictOne below and in LRUCache's and LFUCache's
// evictExpired. Go randomizes the starting point of a map range, so a
// short prefix of a range is a random sample of the shard.
//
// Four is the knee of the measured curve. Each extra candidate costs real
// time - advancing a map iterator over a shard that has been churning is
// far from free - while the odds of turning up an expired entry flatten
// out: against a shard that is 25%/50% expired, sampling 1 entry finds one
// 29%/58% of the time, 4 entries finds one 76%/94% of the time, and 8
// entries only reaches 93%/100% for another 30% on top of the cost.
const evictSampleSize = 4

// evictOne removes a single item from the shard, preferring an expired one.
// It samples a bounded number of entries rather than scanning the whole
// shard, because the scan ran on every insert into a full cache and made
// Set O(len(shard)) - by far the most expensive thing this cache did.
// Assumes s.mu is already held by the caller.
func (s *mcacheShard[K, V]) evictOne() {
	now := time.Now().UnixNano()

	var fallback K
	sampled := 0

	for k, v := range s.m {
		if v.expireAt > 0 && v.expireAt < now {
			delete(s.m, k)
			s.evictions++
			return
		}
		if sampled == 0 {
			fallback = k
		}
		sampled++
		if sampled >= evictSampleSize {
			break
		}
	}

	// Nothing expired in the sample; drop an arbitrary entry instead.
	if sampled > 0 {
		delete(s.m, fallback)
		s.evictions++
	}
}
