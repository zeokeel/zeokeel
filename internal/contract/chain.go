package contract

import "context"

// MaxChainDepth 是同一事件触发的流程链深度上限（规格第 11.4 节）。
const MaxChainDepth = 5

type chainDepthKey struct{}

// WithChainDepth 在上下文中记录当前流程链深度；写入管道据此在事件上写扩展属性 zeokeeldepth（规格第 5.7.2 节）。
func WithChainDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, chainDepthKey{}, depth)
}

// ChainDepth 返回上下文中的流程链深度，未设置时为 0。
func ChainDepth(ctx context.Context) int {
	d, _ := ctx.Value(chainDepthKey{}).(int)
	return d
}
