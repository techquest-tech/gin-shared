//go:build !ram && !no_messaging

package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"go.uber.org/zap"
)

// 编译期断言：Redis 后端必须实现广播能力。
var _ Broadcaster = (*DefaultMessgingService)(nil)

// broadcastResubscribeInitial / broadcastResubscribeMax 是订阅通道意外关闭后的
// 重连退避区间。go-redis 的 PubSub 在普通网络抖动下会自动重连并重新订阅，这里是
// 兜底：只有通道被彻底关闭（连接长期不可用等）时才会走到重订阅。
const (
	broadcastResubscribeInitial = time.Second
	broadcastResubscribeMax     = 30 * time.Second
)

func (msg *DefaultMessgingService) broadcastLogger() *zap.Logger {
	if msg.Logger != nil {
		return msg.Logger
	}
	return zap.NewNop()
}

// PubBroadcast 向 topic 广播一条消息（Redis PUBLISH，JSON 编码）。
// 注意：发布成功 ≠ 有人收到；pub/sub 不持久，订阅端断连期间的消息会丢。
func (msg *DefaultMessgingService) PubBroadcast(ctx context.Context, topic string, payload any) error {
	if topic == "" {
		return errors.New("topic is empty")
	}
	// 先编码再取连接：载荷不可序列化时直接失败，不必先碰 Redis。
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if msg.Client == nil {
		return errors.New("redis client is nil")
	}
	return msg.Client.Publish(ctx, topic, string(raw)).Err()
}

// SubBroadcast 注册广播订阅：每条消息都会交给 processor（fan-out，无 group/ack）。
// 返回后不阻塞，后台 goroutine 常驻；ctx 取消时停止订阅。
func (msg *DefaultMessgingService) SubBroadcast(ctx context.Context, topic string, processor BroadcastProcessor) error {
	if processor == nil {
		return errors.New("processor is empty")
	}
	if topic == "" {
		return errors.New("topic is empty")
	}
	if msg.Client == nil {
		return errors.New("redis client is nil")
	}
	logger := msg.broadcastLogger().With(zap.String("topic", topic), zap.String("mode", "broadcast"))
	go msg.consumeBroadcast(ctx, topic, processor, logger)
	return nil
}

// consumeBroadcast 常驻消费广播频道；通道关闭且 ctx 未取消时退避重订阅。
func (msg *DefaultMessgingService) consumeBroadcast(ctx context.Context, topic string,
	processor BroadcastProcessor, logger *zap.Logger) {
	backoff := broadcastResubscribeInitial
	for {
		if ctx.Err() != nil {
			return
		}

		pubsub := msg.Client.Subscribe(ctx, topic)
		ch := pubsub.Channel()
		logger.Info("broadcast subscriber started")

		for item := range ch {
			backoff = broadcastResubscribeInitial
			if err := processor(ctx, topic, []byte(item.Payload)); err != nil {
				// pub/sub 没有 ack/重投：处理失败只能记日志，由调用方的兜底对账收敛。
				logger.Error("broadcast message handler failed", zap.Error(err))
			}
		}
		_ = pubsub.Close()

		if ctx.Err() != nil {
			logger.Info("broadcast subscriber stopped")
			return
		}

		logger.Warn("broadcast subscription closed unexpectedly, resubscribing",
			zap.Duration("backoff", backoff))
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < broadcastResubscribeMax {
			backoff *= 2
		}
		if backoff > broadcastResubscribeMax {
			backoff = broadcastResubscribeMax
		}
	}
}
