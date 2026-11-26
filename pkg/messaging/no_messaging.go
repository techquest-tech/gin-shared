//go:build no_messaging

package messaging

import (
	"context"
	"time"

	"github.com/techquest-tech/gin-shared/pkg/core"
	"go.uber.org/zap"
)

// MessagingDisabled 是完全禁用消息的空实现（-tags no_messaging）：所有方法静默丢弃。
//
// 与 ram（进程内 channel 投递）的区别：no_messaging 连进程内投递都关闭，用于
// 「完全不需要消息」的精简构建，或彻底剥离消息依赖的场景。两者互斥时 no_messaging
// 优先（见 redis/ram 文件的 //go:build 条件）。
type MessagingDisabled struct{}

func (m *MessagingDisabled) Pub(ctx context.Context, topic string, payload any) error {
	return nil
}

func (m *MessagingDisabled) Sub(ctx context.Context, topic, consumer string, processor Processor) error {
	zap.L().Info("messaging is disabled.")
	return nil
}

func (m *MessagingDisabled) SubBatch(ctx context.Context, topic, consumer string, batchSize int,
	flushInterval time.Duration, processor BatchProcessor) error {
	zap.L().Info("messaging is disabled.")
	return nil
}

func init() {
	core.Provide(func() MessagingService {
		return &MessagingDisabled{}
	})
}
