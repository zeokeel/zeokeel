package contract

import "github.com/zeokeel/zeokeel/internal/brand"

// ReplayText 是幂等重放结果的提示（规格第 10.7 节）。全平台唯一实现：
// registry（调用管道）、platform / federation / data / authz 的幂等占位、确认结果回放都引用它。
const ReplayText = "这是重复请求，记录内容请用 get 读取"

// SealedArgPrefix 标记待确认记录中加密保存的一次性输入（第 10.1.1 节，参数值前缀）。
// registry.SealedPrefix 与 platform.SealedArgPrefix 均以本常量为准，避免两处字面量各自维护。
var SealedArgPrefix = brand.SealedArgPrefix
