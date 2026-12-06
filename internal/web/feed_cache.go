// SPDX-FileCopyrightText: 2026 The Rabbit Hole Authors
// SPDX-License-Identifier: Apache-2.0

package web

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/rs/zerolog/log"

	"github.com/DanielBlei/rabbithole/internal/store"
)

// maxPoolCounts bounds memory: pool keys come from user-chosen filters.
const maxPoolCounts = 32

// feedCache holds the chips and pool count, which come from the items table,
// whose every write bumps the store version. A value is stored under the
// version read before its query, so a write landing in between leaves the
// entry older than the data, never newer.
type feedCache struct {
	mu      sync.Mutex
	version int64
	init    bool
	sources cacheSlot[[]store.SourceCount]
	tags    cacheSlot[[]string]
	pools   map[string]int
}

type cacheSlot[T any] struct {
	val T
	set bool
}

// ok is false when the version cannot be read, which bypasses the cache.
type feedVersion struct {
	n  int64
	ok bool
}

func (s *Web) feedVersion(ctx context.Context) feedVersion {
	n, err := s.db.Version(ctx)
	if err != nil {
		log.Error().Err(err).Msg("read store version")
		return feedVersion{}
	}
	return feedVersion{n: n, ok: true}
}

// advance drops entries of older versions and reports whether v is current; a
// request holding an older version reads through. The caller holds mu.
func (c *feedCache) advance(v feedVersion) bool {
	if !v.ok {
		return false
	}
	if !c.init || v.n > c.version {
		c.init, c.version = true, v.n
		c.sources, c.tags, c.pools = cacheSlot[[]store.SourceCount]{}, cacheSlot[[]string]{}, nil
	}
	return v.n == c.version
}

// The read runs outside the lock so a slow store never blocks other requests;
// two cold requests may both read.
func cachedRead[T any](
	c *feedCache, v feedVersion, slot func() *cacheSlot[T], read func() (T, error),
) (T, error) {
	c.mu.Lock()
	if c.advance(v) {
		if sl := slot(); sl.set {
			val := sl.val
			c.mu.Unlock()
			return val, nil
		}
	}
	c.mu.Unlock()

	val, err := read()
	if err != nil {
		return val, err
	}
	c.mu.Lock()
	if c.advance(v) {
		*slot() = cacheSlot[T]{val: val, set: true}
	}
	c.mu.Unlock()
	return val, nil
}

// The returned slice is shared: callers must not modify it.
func (s *Web) sourceCounts(ctx context.Context, v feedVersion) ([]store.SourceCount, error) {
	c := &s.feed
	return cachedRead(c, v, func() *cacheSlot[[]store.SourceCount] { return &c.sources },
		func() ([]store.SourceCount, error) { return s.db.Sources(ctx) })
}

// The returned slice is shared: callers must not modify it.
func (s *Web) tagOptions(ctx context.Context, v feedVersion) ([]string, error) {
	c := &s.feed
	return cachedRead(c, v, func() *cacheSlot[[]string] { return &c.tags },
		func() ([]string, error) { return s.db.Tags(ctx) })
}

// The key ignores sort and paging, so those views share an entry.
func (s *Web) poolCount(ctx context.Context, v feedVersion, pool store.ListFilter) (int, error) {
	pool.SortBy, pool.Limit, pool.Offset = "", 0, 0
	key, err := json.Marshal(pool)
	if err != nil {
		return s.db.Count(ctx, pool)
	}
	c := &s.feed
	c.mu.Lock()
	if c.advance(v) {
		if n, ok := c.pools[string(key)]; ok {
			c.mu.Unlock()
			return n, nil
		}
	}
	c.mu.Unlock()

	n, err := s.db.Count(ctx, pool)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	if c.advance(v) {
		if c.pools == nil || len(c.pools) >= maxPoolCounts {
			c.pools = map[string]int{}
		}
		c.pools[string(key)] = n
	}
	c.mu.Unlock()
	return n, nil
}
