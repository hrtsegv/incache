package incache

import (
	"hash/maphash"
	"math"
	"runtime"
	"time"
)

// maxShards caps how many shards a cache is split into, regardless of size
// or GOMAXPROCS, to keep per-shard capacity meaningful and per-cache memory
// overhead (one mutex, map and eviction structure per shard) bounded.
const maxShards = 256

// shardingThreshold is the minimum cache size before sharding kicks in.
// Below it, a cache uses a single shard, which is exactly the pre-sharding
// behavior: one lock, one eviction list, strict global LRU/LFU order. This
// keeps small caches (the common case, and what most tests exercise) free
// of both hashing overhead and the "eviction order is now per-shard"
// tradeoff that only pays off at scale.
const shardingThreshold = 1024

// minShardSize is the fewest entries a shard may be sized for. Keys never hash
// perfectly evenly, so some shards fill up and evict while others still have
// room. The smaller the shards, the more capacity that wastes: filled with
// exactly size keys, a cache keeps about 96.5% of them with 128 entries per
// shard, 90% with 16 and 80% with 4. Larger shards waste less but mean fewer
// locks: 256 keeps only about 1% more, and makes a heavily contended cache near
// the sharding threshold noticeably slower.
const minShardSize = 128

// evictSampleSize is how many entries eviction inspects while looking for an
// expired one. It is shared by every cache type: MCache's evictOne, and
// LRUCache's and LFUCache's evictExpired. Go starts a map range at a random
// slot, so a short prefix of a range is a cheap sample of the shard. It is not
// a uniform one: the slots after the starting point are visited in order, so
// entries that are neighbors in the map are sampled together.
//
// Four is the knee of the curve measured on MCache. Each extra candidate
// costs real time - advancing a map iterator over a shard that has been
// churning is far from free - while the odds of turning up an expired entry
// flatten out: against a shard that is 25%/50% expired, sampling 1 entry
// finds one 29%/58% of the time, 4 entries finds one 76%/94% of the time,
// and 8 entries only reaches 93%/100% for another 30% on top of the cost.
const evictSampleSize = 4

// expiryFor returns the expireAt value for an entry stored now with the given
// non-negative TTL: a Unix nano timestamp, or 0 for an entry that never
// expires. Besides a zero TTL, that covers TTLs too long for the timestamp to
// represent (about 235 years), such as math.MaxInt64 used to mean "forever".
// Letting those overflow would produce a negative expireAt, which some methods
// would read as live and others as expired.
func expiryFor(ttl time.Duration) int64 {
	if ttl <= 0 {
		return 0
	}

	now := time.Now().UnixNano()
	if int64(ttl) > math.MaxInt64-now {
		return 0
	}
	return now + int64(ttl)
}

// unfindable reports whether k is not equal to itself, which is true of a
// floating-point NaN and of any array, struct or interface containing one. A
// map accepts such a key but can never find or delete it again, so storing it
// would leak an entry that eviction cannot remove.
func unfindable[K comparable](k K) bool {
	other := k
	return k != other
}

// cacheLineSize is the cache line width on the architectures this library
// targets (64 bytes on amd64 and arm64). It only affects padding, so being
// wrong on an exotic architecture costs a little memory, never correctness.
const cacheLineSize = 64

// cacheLinePad is embedded at the end of every shard struct so that two
// shards allocated back to back can never share a cache line. Without it
// the hot fields of several shards (each only a few words wide) land in one
// line, and a write to one shard's mutex invalidates that line for every
// core working on the others - false sharing that shows up precisely in the
// concurrent workloads sharding exists to speed up.
type cacheLinePad struct {
	_ [cacheLineSize]byte
}

// numShardsFor picks how many shards a cache of the given size should use.
// It scales with GOMAXPROCS so throughput headroom tracks the machine the
// cache runs on, but never splits a cache into shards smaller than
// minShardSize.
//
// The result is always a power of two, which is what lets shardIndexFor
// reduce a hash with a mask instead of a division.
func numShardsFor(size int) int {
	if size < shardingThreshold {
		return 1
	}

	target := runtime.GOMAXPROCS(0) * 4
	shards := 1
	for shards < target && shards < maxShards && shards*2 <= size/minShardSize {
		shards <<= 1
	}
	return shards
}

// shardSizes splits size as evenly as possible across n shards. The
// remainder is distributed across the first shards so the returned sizes
// always sum to exactly size.
func shardSizes(size int, n int) []int {
	sizes := make([]int, n)
	base := size / n
	rem := size % n
	for i := range sizes {
		sizes[i] = base
		if i < rem {
			sizes[i]++
		}
	}
	return sizes
}

// shardHashSeed is process-lifetime and shared across all cache instances:
// it only needs to distribute keys evenly across a given cache's shards, not
// to be unpredictable, so there's no benefit to a per-cache seed.
var shardHashSeed = maphash.MakeSeed()

// shardIndexFor returns which of n shards k belongs to. Comparable is a
// stdlib hash over arbitrary comparable types (Go 1.24+), which is what
// lets caches shard on a generic key type without requiring callers to
// supply their own hash function.
//
// n must be a power of two, as numShardsFor guarantees; the reduction is a
// mask rather than a modulo because a division by a runtime value costs
// tens of cycles on every single cache operation.
func shardIndexFor[K comparable](k K, n int) int {
	if n == 1 {
		return 0
	}
	return int(maphash.Comparable(shardHashSeed, k) & uint64(n-1))
}
