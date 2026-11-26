//go:build ram && !no_messaging

package messaging

import (
	"context"
	"encoding/json"
	"errors"

	"go.uber.org/zap"
)

// 编译期断言：channel 后端同样实现广播能力（与 redis 后端对齐）。
var _ Broadcaster = (*channelMessaging)(nil)

// PubBroadcast 把 payload JSON 编码后投递给 topic 下每个广播订阅者各一份（fan-out）。
// 与 Pub 的差异：不走 consumer group，每个订阅者都收到；用于「通知/失效」类事件。
func (m *channelMessaging) PubBroadcast(ctx context.Context, topic string, payload any) error {
	if topic == "" {
		return errors.New("topic is empty")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	t := m.topic(topic)
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, ch := range t.bcast {
		select {
		case ch <- raw:
		default:
			zap.L().Warn("in-memory broadcast buffer full, message dropped", zap.String("topic", topic))
		}
	}
	return nil
}

// SubBroadcast 注册一个广播订阅者（每个订阅者独立通道，fan-out，无 group/竞争）。
func (m *channelMessaging) SubBroadcast(ctx context.Context, topic string, processor BroadcastProcessor) error {
	if processor == nil {
		return errors.New("processor is empty")
	}
	if topic == "" {
		return errors.New("topic is empty")
	}
	t := m.topic(topic)
	ch := make(chan []byte, defaultChannelBuffer)
	t.mu.Lock()
	t.bcast = append(t.bcast, ch)
	t.mu.Unlock()

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case raw, ok := <-ch:
				if !ok {
					return
				}
				if err := processor(ctx, topic, raw); err != nil {
					zap.L().Error("in-memory broadcast handler failed",
						zap.String("topic", topic), zap.Error(err))
				}
			}
		}
	}()
	return nil
}
