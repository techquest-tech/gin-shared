//go:build !ram && !no_messaging

package messaging

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

// TestBroadcastArgumentValidation 覆盖不需要 Redis 的参数校验分支。
func TestBroadcastArgumentValidation(t *testing.T) {
	svc := &DefaultMessgingService{Logger: zap.NewNop()}

	assert.Error(t, svc.PubBroadcast(context.Background(), "", "payload"), "empty topic must be rejected")

	// 不可 JSON 序列化的载荷：在碰到 Redis 之前就应失败。
	assert.Error(t, svc.PubBroadcast(context.Background(), "t", make(chan int)), "unmarshalable payload must be rejected")

	// 订阅：processor 为空直接报错；client 缺失也不应 panic。
	assert.Error(t, svc.SubBroadcast(context.Background(), "t", nil), "nil processor must be rejected")
	noop := func(ctx context.Context, topic string, payload []byte) error { return nil }
	assert.Error(t, svc.SubBroadcast(context.Background(), "t", noop), "nil redis client must be rejected")
}

// TestBroadcastFanoutToAllSubscribers 是这条通道存在的理由：同一个 topic 上多个
// 订阅者必须**都**收到同一条消息（与 Streams 的组内竞争消费相反）。
func TestBroadcastFanoutToAllSubscribers(t *testing.T) {
	client := testRedisClient(t)
	defer client.Close()

	svc := &DefaultMessgingService{Client: client, Logger: zap.NewNop(), Settings: map[string]int64{}}
	topic := fmt.Sprintf("test.broadcast.%d", time.Now().UnixNano())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// 模拟两个副本各自订阅同一 topic。
	first := make(chan string, 4)
	second := make(chan string, 4)
	require.NoError(t, svc.SubBroadcast(ctx, topic, func(ctx context.Context, topic string, payload []byte) error {
		first <- string(payload)
		return nil
	}))
	require.NoError(t, svc.SubBroadcast(ctx, topic, func(ctx context.Context, topic string, payload []byte) error {
		second <- string(payload)
		return nil
	}))

	waitForSubscribers(t, client, topic, 2)

	require.NoError(t, svc.PubBroadcast(ctx, topic, map[string]string{"owner": "esquel", "md5": "abc"}))

	for name, ch := range map[string]chan string{"first": first, "second": second} {
		select {
		case got := <-ch:
			assert.Contains(t, got, "esquel", "%s should receive the broadcast payload", name)
		case <-time.After(3 * time.Second):
			t.Fatalf("%s did not receive the broadcast message", name)
		}
	}
}

// TestBroadcastHandlerErrorDoesNotStopSubscription 验证 handler 出错只记日志，
// 订阅继续工作（pub/sub 没有重投，不能让一次失败拖死整条订阅）。
func TestBroadcastHandlerErrorDoesNotStopSubscription(t *testing.T) {
	client := testRedisClient(t)
	defer client.Close()

	svc := &DefaultMessgingService{Client: client, Logger: zap.NewNop(), Settings: map[string]int64{}}
	topic := fmt.Sprintf("test.broadcast.err.%d", time.Now().UnixNano())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	delivered := make(chan string, 4)
	require.NoError(t, svc.SubBroadcast(ctx, topic, func(ctx context.Context, topic string, payload []byte) error {
		delivered <- string(payload)
		return fmt.Errorf("handler failed on purpose")
	}))
	waitForSubscribers(t, client, topic, 1)

	require.NoError(t, svc.PubBroadcast(ctx, topic, "m1"))
	require.NoError(t, svc.PubBroadcast(ctx, topic, "m2"))

	for _, want := range []string{`"m1"`, `"m2"`} {
		select {
		case got := <-delivered:
			assert.Equal(t, want, got)
		case <-time.After(3 * time.Second):
			t.Fatalf("subscription stopped after a handler error, missing %s", want)
		}
	}
}

// waitForSubscribers 等待 Redis 侧真正登记了 want 个订阅者，避免「订阅命令还没到
// Redis 就发布」造成的偶发空跑。
func waitForSubscribers(t *testing.T, client *redis.Client, topic string, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		counts, err := client.PubSubNumSub(context.Background(), topic).Result()
		if err == nil && counts[topic] >= int64(want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d broadcast subscriber(s) on %s", want, topic)
}
