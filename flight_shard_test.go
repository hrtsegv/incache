package incache

import (
	"errors"
	"sync"
	"testing"
	"time"
)

type flightShardTestCache struct {
	cache        Cache[int, int]
	groups       []*flightGroup[int, int]
	flightForKey func(int) *flightGroup[int, int]
}

func flightShardTestCases() []struct {
	name string
	new  func() flightShardTestCache
} {
	return []struct {
		name string
		new  func() flightShardTestCache
	}{
		{
			name: "LRU",
			new: func() flightShardTestCache {
				c := NewLRU[int, int](shardingThreshold * 8)
				groups := make([]*flightGroup[int, int], len(c.shards))
				for i, shard := range c.shards {
					groups[i] = &shard.flight
				}
				return flightShardTestCache{
					cache:        c,
					groups:       groups,
					flightForKey: func(k int) *flightGroup[int, int] { return &c.shardFor(k).flight },
				}
			},
		},
		{
			name: "LFU",
			new: func() flightShardTestCache {
				c := NewLFU[int, int](shardingThreshold * 8)
				groups := make([]*flightGroup[int, int], len(c.shards))
				for i, shard := range c.shards {
					groups[i] = &shard.flight
				}
				return flightShardTestCache{
					cache:        c,
					groups:       groups,
					flightForKey: func(k int) *flightGroup[int, int] { return &c.shardFor(k).flight },
				}
			},
		},
		{
			name: "MCache",
			new: func() flightShardTestCache {
				c := NewManual[int, int](shardingThreshold*8, 0)
				groups := make([]*flightGroup[int, int], len(c.shards))
				for i, shard := range c.shards {
					groups[i] = &shard.flight
				}
				return flightShardTestCache{
					cache:        c,
					groups:       groups,
					flightForKey: func(k int) *flightGroup[int, int] { return &c.shardFor(k).flight },
				}
			},
		},
	}
}

func TestGetOrSetFlightGroupsArePerShard(t *testing.T) {
	for _, tc := range flightShardTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.new()
			if len(c.groups) < 2 {
				t.Fatalf("got %d shards, want more than one", len(c.groups))
			}

			const keyA = 0
			groupA := c.flightForKey(keyA)
			if got := c.flightForKey(keyA); got != groupA {
				t.Fatal("same key maps to different flight groups")
			}

			keyB := 1
			for ; keyB < len(c.groups)*1024; keyB++ {
				if c.flightForKey(keyB) != groupA {
					break
				}
			}
			if keyB == len(c.groups)*1024 {
				t.Fatal("could not find a key on a different shard")
			}
			if groupB := c.flightForKey(keyB); groupB == groupA {
				t.Fatal("different shards share a flight group")
			}
		})
	}
}

func TestGetOrSetFlightMapsEmptyAfterConcurrentMixedWorkload(t *testing.T) {
	for _, tc := range flightShardTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.new()
			const (
				workers    = 20
				keyCount   = 320
				iterations = 3
			)

			var ready sync.WaitGroup
			var done sync.WaitGroup
			start := make(chan struct{})
			ready.Add(workers)
			done.Add(workers)

			for worker := 0; worker < workers; worker++ {
				go func(worker int) {
					defer done.Done()
					ready.Done()
					<-start

					for iteration := 0; iteration < iterations; iteration++ {
						for offset := 0; offset < keyCount; offset++ {
							key := (offset + worker*keyCount/workers) % keyCount
							func() {
								defer func() { _ = recover() }()
								loader := func() (int, error) {
									switch key % 23 {
									case 0:
										panic(errors.New("mixed workload panic"))
									case 1:
										return 0, errors.New("mixed workload error")
									default:
										return key, nil
									}
								}
								if (worker+iteration+offset)%2 == 0 {
									_, _ = c.cache.GetOrSet(key, loader)
								} else {
									_, _ = c.cache.GetOrSetWithTimeout(key, loader, time.Minute)
								}
							}()
						}
					}
				}(worker)
			}

			ready.Wait()
			close(start)
			done.Wait()

			for i, group := range c.groups {
				group.mu.Lock()
				n := len(group.m)
				group.mu.Unlock()
				if n != 0 {
					t.Errorf("flight map for shard %d has %d entries after workload", i, n)
				}
			}
		})
	}
}
