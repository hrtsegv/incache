package incache

import "time"

// NoopCache explicitly disables caching. It behaves identically to a size-0
// cache such as NewLRU(0), and its zero value is usable. GetOrSet still
// coalesces concurrent loads for the same key, so switching between NoopCache
// and a size-0 cache never changes the load on a backend. A NoopCache must not
// be copied after first use because its flight group contains a mutex.
type NoopCache[K comparable, V any] struct {
	flight flightGroup[K, V]
}

// NewNoop creates a cache that explicitly disables caching. It behaves
// identically to a size-0 cache such as NewLRU(0), and GetOrSet still
// coalesces concurrent loads for the same key so switching between the two
// never changes the load on a backend. The returned pointer must not be
// copied after first use; the zero value of NoopCache is also usable.
func NewNoop[K comparable, V any]() *NoopCache[K, V] {
	return &NoopCache[K, V]{}
}

func (c *NoopCache[K, V]) Get(K) (V, bool) {
	var zero V
	return zero, false
}

func (c *NoopCache[K, V]) Peek(K) (V, bool) {
	var zero V
	return zero, false
}

func (c *NoopCache[K, V]) Contains(K) bool {
	return false
}

func (c *NoopCache[K, V]) Set(K, V) {}

func (c *NoopCache[K, V]) SetWithTimeout(K, V, time.Duration) {}

// Delete has nothing to remove, but like Delete on any other cache it keeps
// later GetOrSet calls from joining a load that started before it.
func (c *NoopCache[K, V]) Delete(k K) {
	c.flight.forget(k)
}

func (c *NoopCache[K, V]) NotFoundSet(K, V) bool {
	return false
}

func (c *NoopCache[K, V]) NotFoundSetWithTimeout(K, V, time.Duration) bool {
	return false
}

func (c *NoopCache[K, V]) GetOrSet(k K, fn func() (V, error)) (V, error) {
	return c.flight.do(k, func(*call[V]) (V, error) { return fn() })
}

func (c *NoopCache[K, V]) GetOrSetWithTimeout(k K, fn func() (V, error), _ time.Duration) (V, error) {
	return c.GetOrSet(k, fn)
}

func (c *NoopCache[K, V]) GetAll() map[K]V {
	return make(map[K]V)
}

func (c *NoopCache[K, V]) Keys() []K {
	return make([]K, 0)
}

// Purge is Delete for every key.
func (c *NoopCache[K, V]) Purge() {
	c.flight.forgetAll()
}

func (c *NoopCache[K, V]) Count() int {
	return 0
}

func (c *NoopCache[K, V]) Len() int {
	return 0
}

func (c *NoopCache[K, V]) Stats() Stats {
	return Stats{}
}
