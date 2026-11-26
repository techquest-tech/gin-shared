//go:build ram && !no_messaging

package messaging

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// waitFor 轮询直到 cond 为真或超时（避免 channel 投递的异步性造成偶发失败）。
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before deadline")
}

// TestChannelMessagingCompetingConsumers 同一 group 的多个订阅者合起来恰好收到 N 条，
// 每条只被一个消费者处理（channel 的竞争消费语义）。
func TestChannelMessagingCompetingConsumers(t *testing.T) {
	m := newChannelMessaging()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var total int64
	handler := func(ctx context.Context, topic, consumer string, payload []byte) error {
		atomic.AddInt64(&total, 1)
		return nil
	}
	for i := 0; i < 3; i++ {
		if err := m.Sub(ctx, "t", "g", handler); err != nil {
			t.Fatal(err)
		}
	}

	const n = 30
	for i := 0; i < n; i++ {
		if err := m.Pub(ctx, "t", i); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return atomic.LoadInt64(&total) == n })
}

// TestChannelMessagingGroupFanout 不同 group 各自收到全量（组间 fan-out）。
func TestChannelMessagingGroupFanout(t *testing.T) {
	m := newChannelMessaging()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var a, b int64
	if err := m.Sub(ctx, "t", "ga", func(ctx context.Context, topic, consumer string, payload []byte) error {
		atomic.AddInt64(&a, 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Sub(ctx, "t", "gb", func(ctx context.Context, topic, consumer string, payload []byte) error {
		atomic.AddInt64(&b, 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	const n = 5
	for i := 0; i < n; i++ {
		if err := m.Pub(ctx, "t", i); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return atomic.LoadInt64(&a) == n && atomic.LoadInt64(&b) == n })
}

// TestChannelMessagingBroadcastFanout 广播订阅者每个都收到全量。
func TestChannelMessagingBroadcastFanout(t *testing.T) {
	m := newChannelMessaging()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var a, b int64
	if err := m.SubBroadcast(ctx, "t", func(ctx context.Context, topic string, payload []byte) error {
		atomic.AddInt64(&a, 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.SubBroadcast(ctx, "t", func(ctx context.Context, topic string, payload []byte) error {
		atomic.AddInt64(&b, 1)
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	const n = 3
	for i := 0; i < n; i++ {
		if err := m.PubBroadcast(ctx, "t", i); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return atomic.LoadInt64(&a) == n && atomic.LoadInt64(&b) == n })
}

// TestChannelMessagingHandlerErrorContinues handler 报错不中断后续投递（至多一次语义）。
func TestChannelMessagingHandlerErrorContinues(t *testing.T) {
	m := newChannelMessaging()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var got int64
	if err := m.Sub(ctx, "t", "g", func(ctx context.Context, topic, consumer string, payload []byte) error {
		atomic.AddInt64(&got, 1)
		return context.Canceled // 故意报错
	}); err != nil {
		t.Fatal(err)
	}

	const n = 2
	for i := 0; i < n; i++ {
		if err := m.Pub(ctx, "t", i); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool { return atomic.LoadInt64(&got) == n })
}

// TestChannelMessagingBatch 批量消费者按 batchSize 触发一次整批交付，余量由定时器补齐。
func TestChannelMessagingBatch(t *testing.T) {
	m := newChannelMessaging()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var batches [][]int
	if err := m.SubBatch(ctx, "t", "g", 3, 30*time.Millisecond,
		func(ctx context.Context, topic, consumer string, payloads [][]byte) error {
			mu.Lock()
			defer mu.Unlock()
			batches = append(batches, make([]int, len(payloads)))
			return nil
		}); err != nil {
		t.Fatal(err)
	}

	// 3 条触发 size 批量；随后 2 条等定时器 flush。
	for i := 0; i < 5; i++ {
		if err := m.Pub(ctx, "t", i); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		var total int
		for _, b := range batches {
			total += len(b)
		}
		return total == 5
	})

	mu.Lock()
	defer mu.Unlock()
	if len(batches) < 2 {
		t.Fatalf("expected at least 2 batches (size-triggered + timer flush), got %d", len(batches))
	}
	if len(batches[0]) != 3 {
		t.Fatalf("first batch should be size-triggered at 3, got %d", len(batches[0]))
	}
}
