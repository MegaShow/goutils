package caches

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.icytown.com/utils/internal/assert"
)

func TestNewSimpleCache(t *testing.T) {
	t.Parallel()
	removed := make(chan string, 1)
	cache := NewSimpleCache(
		WithCleanDuration[int, string](time.Millisecond),
		WithExpiration[int, string](time.Millisecond),
		WithRemoveFunc(func(_ int, value string) { removed <- value }),
	)
	defer func() { _ = cache.Close() }()
	assert.Nil(t, cache.Set(context.Background(), 1, "expired"))
	select {
	case value := <-removed:
		assert.Equal(t, "expired", value)
	case <-time.After(3 * time.Second):
		t.Fatal("expired entry was not removed")
	}
}

func TestSimpleCache_Close(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	removed := make(map[string]int)
	cache := NewSimpleCache(
		WithCleanDuration[int, string](time.Hour),
		WithRemoveFunc(func(_ int, value string) { removed[value]++ }),
	)
	assert.Nil(t, cache.Set(ctx, 1, "1"))
	assert.Nil(t, cache.Set(ctx, 2, "2"))

	// 测试关闭缓存后清空数据并通知所有移除条目
	assert.Nil(t, cache.Close())
	assert.Equal(t, 1, removed["1"])
	assert.Equal(t, 1, removed["2"])
	assert.Equal(t, ErrClosed, cache.Close())

	// 已失败的缓存保留最初的错误，不再执行移除回调
	failed, failure := newFailedSimpleCache(t)
	assert.Equal(t, failure, failed.Close())
	assert.Equal(t, failure, failed.Close())

	// 并发和回调重入关闭不会重复关闭 channel 或重复通知
	var notifications atomic.Int32
	var reentry Cache[int, string]
	reentry = NewSimpleCache(WithRemoveFunc(func(int, string) {
		notifications.Add(1)
		assert.Equal(t, ErrClosed, reentry.Close())
	}))
	assert.Nil(t, reentry.Set(ctx, 1, "value"))
	results := make(chan error, 10)
	for range 10 {
		go func() { results <- reentry.Close() }()
	}
	succeeded := 0
	for range 10 {
		select {
		case err := <-results:
			if err == nil {
				succeeded++
			} else {
				assert.Equal(t, ErrClosed, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("concurrent close deadlocked")
		}
	}
	assert.Equal(t, 1, succeeded)
	assert.Equal(t, int32(1), notifications.Load())
}

func TestSimpleCache_Get(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	closed := NewSimpleCache(WithLoadFunc(func(context.Context, int) (string, error) {
		t.Error("loader called after close")
		return "unexpected", nil
	}))
	assert.Nil(t, closed.Close())
	closedValue, closedErr := closed.Get(ctx, 1)
	assert.Zero(t, closedValue)
	assert.Equal(t, ErrClosed, closedErr)
	failed, failure := newFailedSimpleCache(t)
	failedValue, failedErr := failed.Get(ctx, 1)
	assert.Zero(t, failedValue)
	assert.Equal(t, failure, failedErr)
	assert.True(t, strings.Contains(failedErr.Error(), "cleanup failed"))
	assert.True(t, strings.Contains(failedErr.Error(), "caches/simple_test.go:"))
	assert.True(t, strings.Contains(failedErr.Error(), "panic("))

	// 加载期间关闭缓存时，写回失败不影响返回加载结果
	loading, release := make(chan struct{}), make(chan struct{})
	closing := NewSimpleCache(WithLoadFunc(func(context.Context, int) (string, error) {
		close(loading)
		<-release
		return "loaded", nil
	}))
	loadResult := make(chan error, 1)
	go func() {
		value, err := closing.Get(ctx, 1)
		assert.Equal(t, "loaded", value)
		loadResult <- err
	}()
	<-loading
	assert.Nil(t, closing.Close())
	close(release)
	assert.Nil(t, <-loadResult)

	cache := NewSimpleCache(WithCleanDuration[int, string](50*time.Millisecond), WithExpiration[int, string](10*time.Millisecond))
	defer func() { _ = cache.Close() }()
	assert.Nil(t, cache.Set(ctx, 1, "1"))

	// 测试获取正常数据
	value, err := cache.Get(ctx, 1)
	assert.Nil(t, err)
	assert.Equal(t, "1", value)

	// 测试找不到正常数据
	value, err = cache.Get(ctx, 2)
	assert.Equal(t, ErrNotFound, err)
	assert.Zero(t, value)

	// 测试找不到过期数据
	time.Sleep(10 * time.Millisecond)
	value, err = cache.Get(ctx, 1)
	assert.Equal(t, ErrNotFound, err)
	assert.Zero(t, value)

	// 测试找不到已清除数据
	time.Sleep(50 * time.Millisecond)
	value, err = cache.Get(ctx, 1)
	assert.Equal(t, ErrNotFound, err)
	assert.Zero(t, value)

	// 测试数据加载
	cacheWithLoader := NewSimpleCache(WithLoadFunc(func(ctx context.Context, key int) (string, error) {
		if key <= 0 {
			return "", ErrNotFound
		}
		return strconv.FormatInt(int64(key), 10), nil
	}))
	defer func() { _ = cacheWithLoader.Close() }()
	value, err = cacheWithLoader.Get(ctx, 0)
	assert.Equal(t, ErrNotFound, err)
	assert.Zero(t, value)
	value, err = cacheWithLoader.Get(ctx, 1)
	assert.Nil(t, err)
	assert.Equal(t, "1", value)

	// 测试访问过期条目不会移除数据或触发回调
	var removed atomic.Int32
	expiredCache := NewSimpleCache(WithExpiration[int, string](time.Millisecond), WithRemoveFunc(func(int, string) { removed.Add(1) }))
	defer func() { _ = expiredCache.Close() }()
	assert.Nil(t, expiredCache.Set(ctx, 1, "1"))
	time.Sleep(time.Millisecond)
	value, err = expiredCache.Get(ctx, 1)
	assert.Equal(t, ErrNotFound, err)
	assert.Zero(t, value)
	assert.Equal(t, int32(0), removed.Load())
	assert.Nil(t, expiredCache.Close())
	assert.Equal(t, int32(1), removed.Load())

	// 测试并发读取返回一致的缓存值
	readerCache := NewSimpleCache[int, string]()
	defer func() { _ = readerCache.Close() }()
	assert.Nil(t, readerCache.Set(ctx, 1, "1"))
	var readers sync.WaitGroup
	for range 10 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			value, err := readerCache.Get(ctx, 1)
			assert.Nil(t, err)
			assert.Equal(t, "1", value)
		}()
	}
	readers.Wait()

	// 测试加载替换旧值后, 移除回调可以读取新值
	started, resume := make(chan struct{}), make(chan struct{})
	loadDone := make(chan error, 1)
	var reentryCache Cache[int, string]
	reentryCache = NewSimpleCache(WithLoadFunc(func(context.Context, int) (string, error) {
		close(started)
		<-resume
		return "loaded", nil
	}), WithRemoveFunc(func(key int, value string) {
		if value == "old" {
			current, err := reentryCache.Get(ctx, key)
			assert.Nil(t, err)
			assert.Equal(t, "loaded", current)
		}
	}))
	defer func() { _ = reentryCache.Close() }()
	go func() { _, err := reentryCache.Get(ctx, 1); loadDone <- err }()
	<-started
	assert.Nil(t, reentryCache.Set(ctx, 1, "old"))
	close(resume)
	select {
	case err := <-loadDone:
		assert.Nil(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("loader removal callback deadlocked")
	}
}

func TestSimpleCache_Set(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	closed := NewSimpleCache[int, string]()
	assert.Nil(t, closed.Close())
	assert.Equal(t, ErrClosed, closed.Set(ctx, 1, "value"))
	failed, failure := newFailedSimpleCache(t)
	assert.Equal(t, failure, failed.Set(ctx, 1, "value"))
	cache := NewSimpleCache[int, string]()
	defer func() { _ = cache.Close() }()
	assert.Nil(t, cache.Set(ctx, 1, "1"))
	value, err := cache.Get(ctx, 1)
	assert.Nil(t, err)
	assert.Equal(t, "1", value)

	// 测试替换旧值时通知移除, 回调在锁外执行
	removed := make(map[string]int)
	var replacementCache Cache[int, string]
	replacementCache = NewSimpleCache(WithRemoveFunc(func(key int, value string) {
		removed[value]++
		if value == "1" {
			current, err := replacementCache.Get(ctx, key)
			assert.Nil(t, err)
			assert.Equal(t, "2", current)
			assert.Nil(t, replacementCache.Set(ctx, 2, "3"))
		}
	}))
	defer func() { _ = replacementCache.Close() }()
	assert.Nil(t, replacementCache.Set(ctx, 1, "1"))
	setDone := make(chan struct{})
	go func() { _ = replacementCache.Set(ctx, 1, "2"); close(setDone) }()
	select {
	case <-setDone:
	case <-time.After(3 * time.Second):
		t.Fatal("replacement callback deadlocked")
	}
	assert.Equal(t, 1, removed["1"])
	assert.Equal(t, 0, removed["2"])

	// 测试容量为一时写入新值会逐出旧值
	capacityRemoved := make(map[string]int)
	capacityCache := NewSimpleCache(WithSize[int, string](1), WithRemoveFunc(func(_ int, value string) { capacityRemoved[value]++ }))
	defer func() { _ = capacityCache.Close() }()
	assert.Nil(t, capacityCache.Set(ctx, 1, "1"))
	assert.Nil(t, capacityCache.Set(ctx, 2, "2"))
	assert.Equal(t, 1, capacityRemoved["1"])
	assert.Equal(t, 0, capacityRemoved["2"])
	value, err = capacityCache.Get(ctx, 2)
	assert.Nil(t, err)
	assert.Equal(t, "2", value)

	// 测试配置后台清理后, 写入仍立即遵守容量上限
	var limitedRemoved atomic.Int32
	limitedCache := NewSimpleCache(WithSize[int, int](2), WithCleanDuration[int, int](time.Hour), WithRemoveFunc(func(int, int) { limitedRemoved.Add(1) }))
	defer func() { _ = limitedCache.Close() }()
	assert.Nil(t, limitedCache.Set(ctx, 1, 1))
	assert.Nil(t, limitedCache.Set(ctx, 2, 2))
	assert.Nil(t, limitedCache.Set(ctx, 1, 3))
	valueAtTwo, err := limitedCache.Get(ctx, 2)
	assert.Nil(t, err)
	assert.Equal(t, 2, valueAtTwo)
	assert.Nil(t, limitedCache.Set(ctx, 3, 3))
	assert.Equal(t, int32(2), limitedRemoved.Load())

	// 测试并发写入不会超过容量, 每个移除值仅回调一次
	var removedCount atomic.Int32
	concurrentCache := NewSimpleCache(WithSize[int, int](2), WithRemoveFunc(func(int, int) { removedCount.Add(1) }))
	var writers sync.WaitGroup
	start := make(chan struct{})
	for key := range 100 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			<-start
			_ = concurrentCache.Set(ctx, key, key)
		}()
	}
	close(start)
	writers.Wait()
	assert.Equal(t, int32(98), removedCount.Load())
	assert.Nil(t, concurrentCache.Close())
	assert.Equal(t, int32(100), removedCount.Load())
}

// newFailedSimpleCache creates a cache whose background cleanup has failed.
//
// newFailedSimpleCache 创建一个后台清理已失败的缓存
func newFailedSimpleCache(t *testing.T) (Cache[int, string], error) {
	t.Helper()
	ctx := context.Background()
	started := make(chan struct{})
	var armed atomic.Bool
	armed.Store(true)
	cache := NewSimpleCache(
		WithCleanDuration[int, string](time.Millisecond),
		WithExpiration[int, string](time.Millisecond),
		WithRemoveFunc(func(key int, _ string) {
			if key == 1 && armed.Swap(false) {
				close(started)
				panic("cleanup failed")
			}
		}),
	)
	t.Cleanup(func() {
		armed.Store(false)
		_ = cache.Close()
	})
	assert.Nil(t, cache.Set(ctx, 1, "expired"))
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	select {
	case <-started:
	case <-timeout.C:
		t.Fatal("background removal did not start")
	}

	// 回调发出信号后，恢复处理仍可能未完成，通过公开操作等待错误可见
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if err := cache.Set(ctx, 2, "probe"); err != nil {
			return cache, err
		}
		select {
		case <-ticker.C:
		case <-timeout.C:
			t.Fatal("cleanup panic was not recorded")
		}
	}
}
