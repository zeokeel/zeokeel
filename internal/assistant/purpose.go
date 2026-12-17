package assistant

import "context"

// 模型用途（多模型按用途选用，第 21.15 节，ADR-279）。SettingsSource 的实现按上下文中的用途返回对应模型的接入参数；
// 没有用途时返回默认模型。员工侧没有模型选择，用途只由调用方（构建助手、Agent 运行时）决定。
const (
	PurposePersonal = "personal" // 个人助理对话（含 Skill）
	PurposeData     = "data"     // 数据问答
	PurposeBuild    = "build"    // 应用构建
	PurposeRoutine  = "routine"  // 定时任务
	PurposeLight    = "light"    // 摘要、标题等轻任务
)

type purposeKey struct{}
type modelKeyKey struct{}

// WithModelPurpose 在上下文中标注本次模型调用的用途。
func WithModelPurpose(ctx context.Context, purpose string) context.Context {
	return context.WithValue(ctx, purposeKey{}, purpose)
}

// ModelPurposeFrom 返回上下文中的用途；未标注时为空（默认模型）。
func ModelPurposeFrom(ctx context.Context) string {
	v, _ := ctx.Value(purposeKey{}).(string)
	return v
}

// WithModelKey 指定使用某个已保存的模型（管理员测试连接用，优先于用途）。
func WithModelKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, modelKeyKey{}, key)
}

// ModelKeyFrom 返回上下文中指定的模型 key；未指定时为空。
func ModelKeyFrom(ctx context.Context) string {
	v, _ := ctx.Value(modelKeyKey{}).(string)
	return v
}
