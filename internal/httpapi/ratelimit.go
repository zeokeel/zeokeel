package httpapi

import "golang.org/x/time/rate"

// 匿名端点的按 IP 限流（ADR-086，第 16.1 节 "匿名入口"）：进程内令牌桶，多实例各自计数。
// 默认每 IP 每分钟 30 次、突发 20，防止扫描；业务上的次数限制（每 IP 每小时、每表单每天）由后端按定义判断。
const (
	DefaultPublicRate  = rate.Limit(30.0 / 60)
	DefaultPublicBurst = 20
)
