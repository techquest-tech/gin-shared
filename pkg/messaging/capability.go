package messaging

// RedisStreamsBackend 标记一个 MessagingService 后端就是 Redis Streams。
//
// 为什么需要它：monitor 数据面（monitor.tracing / schedule / error / connection 四条流）
// 及其消费端（monitor-adaptor 的 XREADGROUP / XPENDING / XTRIM）依赖 Redis Streams
// 的专属语义（consumer group、pending 重投、MAXLEN 裁剪），不是任意 MessagingService
// 后端都能承载。调用方（如 monitor 的 EnableRedisAdaptors）在切换 adaptor 之前需要
// 判断「当前注入的 messaging 后端到底是不是 Redis Streams」。
//
// 用法：用类型断言 `ms.(RedisStreamsBackend)`，而不是断言具体类型
// `*DefaultMessgingService`——这样实现可以被重构、测试替身也能声明同一能力。
//
// redisStreamsBackend 是 unexported 标记方法，只有本包内的类型才能实现，外部包
// 无法伪造「我是 Redis Streams」。
type RedisStreamsBackend interface {
	MessagingService
	redisStreamsBackend()
}
