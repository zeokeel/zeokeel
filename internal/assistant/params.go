package assistant

import "github.com/zeokeel/zeokeel/internal/contract"

// 模型参数（ADR-520，第 14.2 节）：校验规则见 contract.ValidateModelParams。

// applyModelParams 把模型参数并入请求体；保留字段跳过（防御未经校验的旧数据）。
func applyModelParams(provider string, body map[string]any, params map[string]any) {
	for k, v := range params {
		if contract.IsReservedModelParam(provider, k) {
			continue
		}
		body[k] = v
	}
}
