//go:build unit

package redissession

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestStoreRoundTripAndSingleUse(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := New(rdb, "oauth:test", time.Minute)
	ctx := context.Background()

	require.NoError(t, store.Set(ctx, "sid", map[string]string{"state": "state"}))
	var got map[string]string
	ok, err := store.Get(ctx, "sid", &got)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "state", got["state"])

	ok, err = store.TryConsume(ctx, "sid")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = store.TryConsume(ctx, "sid")
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, store.Delete(ctx, "sid"))
	ok, err = store.Get(ctx, "sid", &got)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestStoreTakeIsSingleUse(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := New(rdb, "oauth:session:test", time.Minute)
	ctx := context.Background()
	require.NoError(t, store.Set(ctx, "abc", map[string]string{"state": "s1"}))

	var first map[string]string
	ok, err := store.Take(ctx, "abc", &first)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "s1", first["state"])

	var second map[string]string
	ok, err = store.Take(ctx, "abc", &second)
	require.NoError(t, err)
	require.False(t, ok)
	require.False(t, mr.Exists("oauth:session:test:abc"))
}

func TestStoreConcurrentTakeReturnsOneSession(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := New(rdb, "oauth:session:test", time.Minute)
	ctx := context.Background()
	require.NoError(t, store.Set(ctx, "abc", "value"))
	type result struct {
		value string
		ok    bool
		err   error
	}
	const workers = 16
	start := make(chan struct{})
	results := make(chan result, workers)
	for range workers {
		go func() {
			<-start
			var r result
			r.ok, r.err = store.Take(ctx, "abc", &r.value)
			results <- r
		}()
	}
	close(start)
	winners := 0
	for range workers {
		r := <-results
		require.NoError(t, r.err)
		if r.ok {
			require.Equal(t, "value", r.value)
			winners++
		}
	}
	require.Equal(t, 1, winners)
}
