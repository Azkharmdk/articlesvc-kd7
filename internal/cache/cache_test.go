package cache

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"articlesvc-kd7/internal/metrics"
	"articlesvc-kd7/internal/model"
)

func TestBoundedArticleCacheHitMissAndTTL(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	c := NewBoundedArticleCache(true, 10, 5*time.Second, time.Second, metrics.NewRegistry()).
		WithClock(func() time.Time { return now })

	var calls int
	loader := func(context.Context) (model.ListArticlesResponse, error) {
		calls++
		return model.ListArticlesResponse{Limit: 20, Items: []model.Article{{ID: "a1"}}}, nil
	}

	resp, hit, err := c.GetOrLoad(context.Background(), "k1", loader)
	if err != nil || hit || calls != 1 || len(resp.Items) != 1 {
		t.Fatalf("first load mismatch: resp=%+v hit=%v calls=%d err=%v", resp, hit, calls, err)
	}

	_, hit, err = c.GetOrLoad(context.Background(), "k1", loader)
	if err != nil || !hit || calls != 1 {
		t.Fatalf("expected cache hit with calls=1, got hit=%v calls=%d err=%v", hit, calls, err)
	}

	// Advance past TTL and verify loader runs again.
	now = now.Add(6 * time.Second)
	_, hit, err = c.GetOrLoad(context.Background(), "k1", loader)
	if err != nil || hit || calls != 2 {
		t.Fatalf("expected cache miss after TTL expiry, got hit=%v calls=%d err=%v", hit, calls, err)
	}
}

func TestBoundedArticleCacheLRUEviction(t *testing.T) {
	c := NewBoundedArticleCache(true, 2, time.Minute, time.Second, nil)

	loadID := func(id string) func(context.Context) (model.ListArticlesResponse, error) {
		return func(context.Context) (model.ListArticlesResponse, error) {
			return model.ListArticlesResponse{Items: []model.Article{{ID: id}}}, nil
		}
	}

	_, _, _ = c.GetOrLoad(context.Background(), "k1", loadID("1"))
	_, _, _ = c.GetOrLoad(context.Background(), "k2", loadID("2"))
	// Touch k1 so k2 becomes least-recently used.
	_, hit, _ := c.GetOrLoad(context.Background(), "k1", loadID("1"))
	if !hit {
		t.Fatal("expected k1 to be cached")
	}

	// Inserting k3 should evict k2 while keeping k1.
	_, _, _ = c.GetOrLoad(context.Background(), "k3", loadID("3"))
	if c.Len() != 2 {
		t.Fatalf("expected cache len 2, got %d", c.Len())
	}

	_, hitK1, _ := c.GetOrLoad(context.Background(), "k1", loadID("1"))
	_, hitK2, _ := c.GetOrLoad(context.Background(), "k2", loadID("2"))
	if !hitK1 {
		t.Fatal("expected k1 to remain in cache")
	}
	if hitK2 {
		t.Fatal("expected k2 to be evicted")
	}
}

func TestBoundedArticleCacheDoesNotCacheErrors(t *testing.T) {
	c := NewBoundedArticleCache(true, 5, time.Minute, time.Second, nil)
	wantErr := errors.New("db down")

	_, _, err := c.GetOrLoad(context.Background(), "k1", func(context.Context) (model.ListArticlesResponse, error) {
		return model.ListArticlesResponse{}, wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("expected %v, got %v", wantErr, err)
	}
	if c.Len() != 0 {
		t.Fatalf("expected empty cache after error, got len=%d", c.Len())
	}
}

func TestBoundedArticleCacheSingleflightDeduplication(t *testing.T) {
	c := NewBoundedArticleCache(true, 10, time.Minute, 2*time.Second, metrics.NewRegistry())

	var loaderCalls atomic.Int32
	gate := make(chan struct{})
	loader := func(context.Context) (model.ListArticlesResponse, error) {
		loaderCalls.Add(1)
		<-gate
		return model.ListArticlesResponse{Items: []model.Article{{ID: "shared"}}}, nil
	}

	const workers = 30
	var wg sync.WaitGroup
	wg.Add(workers)
	errs := make(chan error, workers)

	for range workers {
		go func() {
			defer wg.Done()
			resp, _, err := c.GetOrLoad(context.Background(), "hot-key", loader)
			if err != nil {
				errs <- err
				return
			}
			if len(resp.Items) != 1 || resp.Items[0].ID != "shared" {
				errs <- errors.New("unexpected response item")
			}
		}()
	}

	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("worker error: %v", err)
	}
	if got := loaderCalls.Load(); got != 1 {
		t.Fatalf("expected singleflight to execute loader once, got %d", got)
	}
}
