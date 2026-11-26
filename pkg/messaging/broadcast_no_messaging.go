//go:build no_messaging

package messaging

import (
	"context"

	"go.uber.org/zap"
)

// 编译期断言：no_messaging 空实现同样「实现」Broadcaster（空实现），
// 调用方的类型断言照常命中，只是所有广播被静默丢弃。
var _ Broadcaster = (*MessagingDisabled)(nil)

// PubBroadcast 在消息被禁用时静默丢弃。
func (m *MessagingDisabled) PubBroadcast(ctx context.Context, topic string, payload any) error {
	return nil
}

// SubBroadcast 在消息被禁用时只记日志，不启动任何订阅。
func (m *MessagingDisabled) SubBroadcast(ctx context.Context, topic string, processor BroadcastProcessor) error {
	zap.L().Info("messaging is disabled, broadcast subscription ignored", zap.String("topic", topic))
	return nil
}
