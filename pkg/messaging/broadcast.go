package messaging

import (
	"context"
)

// ============================================================================
// 广播通道（Redis Pub/Sub）
//
// 为什么需要它：MessagingService（Redis Streams）的订阅是「consumer group 内竞争
// 消费」——一条消息只会投递给组内的**一个**消费者。这对「搬数据」是优点（多副本
// 不重复处理），但对「通知类事件」是缺点：配置变更、缓存失效这类事件需要**每个副本
// 都收到**。
//
// 这里并列提供一条广播通道：基于 Redis PUBLISH/SUBSCRIBE，语义是原生 fan-out ——
// 每个订阅者都会收到每一条消息，没有 group、没有 ack、没有 pending。
//
// 与 Streams 的分工（选型请严格遵守）：
//
//	| 需求                        | 用哪个            |
//	|-----------------------------|-------------------|
//	| 业务数据搬运，不能丢        | MessagingService  |
//	| 多副本只能处理一次          | MessagingService  |
//	| 通知 / 失效 / 重新加载提示  | Broadcaster       |
//
// 重要限制：Redis Pub/Sub **不持久**。订阅端断连期间的消息永久丢失，重连也不会补投。
// 所以广播只允许用于「可以重放/可以自行对账」的提示语义（例如收到通知后去 DB 重读
// 最新配置）；绝不能承载业务数据。需要收敛保证的调用方，应自行加低频兜底对账。
//
// 另一个容易忽略的点：Redis Pub/Sub 的频道是**实例级、不分 db**（PUBLISH 不受
// SELECT 影响）。多个环境/业务共用同一个 Redis 实例时，频道名必须带环境或应用前缀。
// ============================================================================

// BroadcastProcessor 处理一条广播消息。
//
// 与 Processor 的区别：没有 consumer/group 概念，也没有确认语义——pub/sub 不支持
// ack 与重投，返回 error 只会被记录日志。
//
// 这里刻意声明为**类型别名**（=）而不是新类型：别名与匿名函数类型完全等价，于是
// 无法立即升级 gin-shared 的调用方可以在本地声明一份同样方法集的接口（processor 用
// 匿名函数类型）并通过类型断言命中本实现，而不必等待本库发版。
type BroadcastProcessor = func(ctx context.Context, topic string, payload []byte) error

// Broadcaster 是 MessagingService 的**可选能力**：多副本广播（Redis Pub/Sub）。
//
// 之所以单列一个接口、而不是把方法加到 MessagingService：两者投递语义互斥（fan-out
// vs 竞争消费、至多一次 vs 至少一次），混在同一个接口里会让调用方难以判断该用哪个；
// 同时其它后端/测试替身不必实现它，调用方用类型断言降级即可。
type Broadcaster interface {
	// PubBroadcast 广播一条消息（JSON 编码）。发布失败只返回错误，不影响调用方主流程。
	PubBroadcast(ctx context.Context, topic string, payload any) error
	// SubBroadcast 注册广播订阅：后台常驻，每条消息都会交给 processor。返回后不再
	// 阻塞，ctx 取消时停止订阅。实现负责断线重连后重新订阅。
	SubBroadcast(ctx context.Context, topic string, processor BroadcastProcessor) error
}
