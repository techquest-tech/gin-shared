//go:build ram && !no_messaging

package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/techquest-tech/gin-shared/pkg/core"
	"go.uber.org/zap"
)

// channelMessaging 是基于 Go channel 的进程内消息实现，供单节点部署（-tags ram）：
// 不依赖 Redis，事件在同一进程内按「topic + consumer group」投递。
//
// 与默认 Redis Streams 后端的语义对照：
//   - Pub   → 给该 topic 下每个 consumer group 各投一份（组间 fan-out）；
//   - Sub   → 同一 group 内多个订阅者竞争消费（channel 保证一条消息只被一个读取者
//     拿走），不同 group 各拿一份；processor 收到的 consumer 参数即 group 名；
//   - SubBatch → 在同一 group 上竞争消费并聚合，到 batchSize 或 flushInterval 交付整批。
//
// 内存实现的固有差异（有意为之，非 bug）：
//   - 不持久、不重投：processor / BatchProcessor 返回 error 只记日志并丢弃该消息或
//     批次——没有 pending 存储可重投，语义为「至多一次」。需要「至少一次 + 重投」的
//     部署请用默认的 redis 后端。
//   - 有界缓冲：每个 group 通道缓冲 defaultChannelBuffer 条，写满时丢弃并告警，避免
//     慢消费者拖死生产者、或 handler 内再 Pub 造成死锁（非阻塞投递）。
//   - 订阅是进程生命周期：通道在首次 Sub/SubBroadcast 时惰性创建，ctx 取消只停读取
//     goroutine、不回收通道（与现有用法——启动期注册、常驻消费——匹配）。
const defaultChannelBuffer = 1024

type channelMessaging struct {
	mu     sync.RWMutex
	topics map[string]*channelTopic
}

type channelTopic struct {
	mu     sync.Mutex
	groups map[string]chan []byte // group 名 -> 共享通道（组内竞争消费）
	bcast  []chan []byte          // 广播订阅者（每个订阅者独立通道，fan-out）
}

func newChannelMessaging() *channelMessaging {
	return &channelMessaging{topics: make(map[string]*channelTopic)}
}

// topic 取/建一个 topic 状态。
func (m *channelMessaging) topic(name string) *channelTopic {
	m.mu.RLock()
	t, ok := m.topics[name]
	m.mu.RUnlock()
	if ok {
		return t
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.topics[name]; ok {
		return t
	}
	t = &channelTopic{groups: make(map[string]chan []byte)}
	m.topics[name] = t
	return t
}

// group 取/建一个 group 的共享通道。
func (t *channelTopic) group(name string) chan []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	if ch, ok := t.groups[name]; ok {
		return ch
	}
	ch := make(chan []byte, defaultChannelBuffer)
	t.groups[name] = ch
	return ch
}

// Pub 把 payload JSON 编码后投递给 topic 下每个 group 各一份。
func (m *channelMessaging) Pub(ctx context.Context, topic string, payload any) error {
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
	for group, ch := range t.groups {
		select {
		case ch <- raw:
		default:
			zap.L().Warn("in-memory messaging group buffer full, message dropped",
				zap.String("topic", topic), zap.String("group", group))
		}
	}
	return nil
}

// Sub 在 group 上注册一个竞争消费者。processor 返回 error 只记日志（不重投）。
func (m *channelMessaging) Sub(ctx context.Context, topic, consumer string, processor Processor) error {
	if processor == nil {
		return errors.New("processor is empty")
	}
	if topic == "" || consumer == "" {
		return errors.New("topic and consumer are required")
	}
	ch := m.topic(topic).group(consumer)
	go func() {
		logger := zap.L().With(zap.String("topic", topic), zap.String("group", consumer))
		for {
			select {
			case <-ctx.Done():
				return
			case raw, ok := <-ch:
				if !ok {
					return
				}
				if err := processor(ctx, topic, consumer, raw); err != nil {
					logger.Error("in-memory message handler failed, dropping", zap.Error(err))
				}
			}
		}
	}()
	return nil
}

// SubBatch 在 group 上注册一个竞争消费者，聚合后整批交付；handler 出错丢弃整批。
func (m *channelMessaging) SubBatch(ctx context.Context, topic, consumer string,
	batchSize int, flushInterval time.Duration, processor BatchProcessor) error {
	if processor == nil {
		return errors.New("processor is empty")
	}
	if topic == "" || consumer == "" {
		return errors.New("topic and consumer are required")
	}
	if flushInterval <= 0 {
		flushInterval = time.Second
	}
	ch := m.topic(topic).group(consumer)
	go func() {
		logger := zap.L().With(zap.String("topic", topic), zap.String("group", consumer))
		cap := batchSize
		if cap < 1 {
			cap = 1
		}
		buf := make([][]byte, 0, cap)
		timer := time.NewTimer(flushInterval)
		defer timer.Stop()

		flush := func() {
			if len(buf) == 0 {
				return
			}
			batch := buf
			buf = nil
			if err := processor(ctx, topic, consumer, batch); err != nil {
				logger.Error("in-memory batch handler failed, dropping batch",
					zap.Int("size", len(batch)), zap.Error(err))
			}
		}
		resetTimer := func() {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(flushInterval)
		}

		for {
			select {
			case <-ctx.Done():
				return
			case raw, ok := <-ch:
				if !ok {
					return
				}
				buf = append(buf, raw)
				if batchSize > 0 && len(buf) >= batchSize {
					flush()
					resetTimer()
				}
			case <-timer.C:
				flush()
				timer.Reset(flushInterval)
			}
		}
	}()
	return nil
}

func init() {
	core.Provide(func() MessagingService {
		return newChannelMessaging()
	})
}
