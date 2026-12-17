package assistant

import "context"

type thinkingSinkKey struct{}

// WithThinkingSink 返回携带思考回调的上下文（ADR-325）：模型返回思考 / 推理内容时逐段调用 fn。
// Provider 接口不变；不需要思考内容的调用方不传即可。fn 为 nil 时等同未设置。
func WithThinkingSink(ctx context.Context, fn func(string)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, thinkingSinkKey{}, fn)
}

// ThinkingSinkFrom 返回上下文中的思考回调，没有时为 nil。
func ThinkingSinkFrom(ctx context.Context) func(string) {
	fn, _ := ctx.Value(thinkingSinkKey{}).(func(string))
	return fn
}
