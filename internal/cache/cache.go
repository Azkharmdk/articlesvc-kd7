package cache

import (
	"container/list"
	"context"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"articlesvc-kd7/internal/metrics"
	"articlesvc-kd7/internal/model"
)

// ListCache defines caching + stampede protection for GET /articles queries.
type ListCache interface {
	GetOrLoad(
		ctx context.Context,
		key string,
		loader func(context.Context) (model.ListArticlesResponse, error),
	) (model.ListArticlesResponse, bool, error)
}

type cacheEntry struct {
	key       string
	value     model.ListArticlesResponse
	expiresAt time.Time
}

// BoundedArticleCache is a thread-safe bounded LRU cache with short-TTL expiration
// and singleflight deduplication for bursty read traffic.
type BoundedArticleCache struct {
	enabled      bool
	maxEntries   int
	ttl          time.Duration
	queryTimeout time.Duration
	now          func() time.Time
	metrics      *metrics.Registry

	mu    sync.Mutex
	items map[string]*list.Element
	order *list.List
	sf    singleflight.Group
}

// NewBoundedArticleCache creates a new bounded LRU/TTL cache.
func NewBoundedArticleCache(
	enabled bool,
	maxEntries int,
	ttl time.Duration,
	queryTimeout time.Duration,
	reg *metrics.Registry,
) *BoundedArticleCache {
	if queryTimeout <= 0 {
		queryTimeout = 5 * time.Second
	}
	return &BoundedArticleCache{
		enabled:      enabled && maxEntries > 0 && ttl > 0,
		maxEntries:   maxEntries,
		ttl:          ttl,
		queryTimeout: queryTimeout,
		now:          time.Now,
		metrics:      reg,
		items:        make(map[string]*list.Element),
		order:        list.New(),
	}
}

// WithClock overrides the time source for deterministic unit tests.
func (c *BoundedArticleCache) WithClock(now func() time.Time) *BoundedArticleCache {
	c.now = now
	return c
}

// GetOrLoad returns a cached response if fresh, otherwise uses singleflight to ensure
// only one concurrent caller executes loader for the same key.
func (c *BoundedArticleCache) GetOrLoad(
	ctx context.Context,
	key string,
	loader func(context.Context) (model.ListArticlesResponse, error),
) (model.ListArticlesResponse, bool, error) {
	if c.enabled {
		if val, ok := c.get(key); ok {
			c.recordOutcome("hit")
			return val, true, nil
		}
		c.recordOutcome("miss")
	} else {
		c.recordOutcome("bypass")
	}

	// Detach caller cancellation so one client closing its connection does not abort
	// the shared DB load for other concurrent waiters in the same singleflight group.
	loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.queryTimeout)

	ch := c.sf.DoChan(key, func() (any, error) {
		defer cancel()
		val, err := loader(loadCtx)
		if err != nil {
			return model.ListArticlesResponse{}, err
		}
		if c.enabled {
			c.set(key, val)
		}
		return val, nil
	})

	select {
	case <-ctx.Done():
		return model.ListArticlesResponse{}, false, ctx.Err()
	case res := <-ch:
		if res.Shared && c.metrics != nil {
			c.metrics.SingleflightSharedTotal.Inc()
		}
		if res.Err != nil {
			return model.ListArticlesResponse{}, false, res.Err
		}
		return res.Val.(model.ListArticlesResponse), false, nil
	}
}

func (c *BoundedArticleCache) get(key string) (model.ListArticlesResponse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return model.ListArticlesResponse{}, false
	}

	entry := elem.Value.(*cacheEntry)
	if c.now().After(entry.expiresAt) {
		c.removeElement(elem)
		return model.ListArticlesResponse{}, false
	}

	c.order.MoveToFront(elem)
	return entry.value, true
}

func (c *BoundedArticleCache) set(key string, val model.ListArticlesResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()

	expiresAt := c.now().Add(c.ttl)
	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*cacheEntry)
		entry.value = val
		entry.expiresAt = expiresAt
		c.order.MoveToFront(elem)
		return
	}

	if c.order.Len() >= c.maxEntries {
		if oldest := c.order.Back(); oldest != nil {
			c.removeElement(oldest)
		}
	}

	elem := c.order.PushFront(&cacheEntry{
		key:       key,
		value:     val,
		expiresAt: expiresAt,
	})
	c.items[key] = elem
}

func (c *BoundedArticleCache) removeElement(elem *list.Element) {
	entry := elem.Value.(*cacheEntry)
	delete(c.items, entry.key)
	c.order.Remove(elem)
}

func (c *BoundedArticleCache) recordOutcome(result string) {
	if c.metrics != nil {
		c.metrics.CacheRequestsTotal.WithLabelValues(result).Inc()
	}
}

// Len returns the current number of cached entries (primarily for tests).
func (c *BoundedArticleCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}
