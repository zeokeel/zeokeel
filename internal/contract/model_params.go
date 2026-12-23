package contract

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// 模型参数（ADR-520，第 14.2 节）：管理员按模型填写的额外请求参数（如 temperature、top_p、reasoning），
// 原样并入发给模型服务的请求体顶层。平台控制的字段（模型名、消息、工具、流式、输出上限）不能由参数覆盖。
// 校验规则由 platform（保存时）与 assistant（发送时）共用，故放在这里。

// 模型参数的数量与大小上限。
const (
	MaxModelParams      = 20
	MaxModelParamsBytes = 8 * 1024
	maxModelParamKeyLen = 64
)

var modelParamKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// reservedModelParams 是各协议中由平台填写、不能被模型参数覆盖的请求体字段（键为 assistant 的协议名）。
// bounded: 只读常量表，启动后不修改。
var reservedModelParams = map[string][]string{
	"openai_compatible": {"model", "messages", "stream", "stream_options", "tools", "max_tokens", "max_completion_tokens"},
	"openai_responses":  {"model", "input", "instructions", "stream", "tools", "max_output_tokens"},
	"anthropic":         {"model", "messages", "system", "stream", "tools", "max_tokens"},
}

// ReservedModelParams 返回协议的保留字段（按字母序）；provider 为空时返回全部协议保留字段的并集，未知协议返回 nil。
func ReservedModelParams(provider string) []string {
	var r []string
	if provider == "" {
		for _, ks := range reservedModelParams {
			for _, k := range ks {
				if !slices.Contains(r, k) {
					r = append(r, k)
				}
			}
		}
	} else {
		r = append(r, reservedModelParams[provider]...)
	}
	sort.Strings(r)
	return r
}

// IsReservedModelParam 报告 key 是否是协议的保留字段；provider 为空时按全部协议判断。
func IsReservedModelParam(provider, key string) bool {
	if provider == "" {
		for p := range reservedModelParams {
			if IsReservedModelParam(p, key) {
				return true
			}
		}
		return false
	}
	return slices.Contains(reservedModelParams[provider], key)
}

// ValidateModelParams 校验模型参数；通过时返回空串，否则返回给管理员看的原因。
// provider 为空（协议未定，如默认模型的设置项单独保存）时按全部协议的保留字段校验。
func ValidateModelParams(provider string, params map[string]any) string {
	if len(params) == 0 {
		return ""
	}
	if len(params) > MaxModelParams {
		return fmt.Sprintf("模型参数最多 %d 个", MaxModelParams)
	}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if k == "" || len(k) > maxModelParamKeyLen {
			return fmt.Sprintf("参数名长度应为 1–%d 个字符", maxModelParamKeyLen)
		}
		if !modelParamKeyRe.MatchString(k) {
			return fmt.Sprintf("参数名 %q 只能包含字母、数字、下划线、点和连字符，且以字母或下划线开头", k)
		}
		if IsReservedModelParam(provider, k) {
			return fmt.Sprintf("参数 %q 由平台填写，不能在模型参数中设置（保留：%s）", k, strings.Join(ReservedModelParams(provider), "、"))
		}
	}
	b, err := json.Marshal(params)
	if err != nil {
		return "模型参数不是有效的 JSON：" + err.Error()
	}
	if len(b) > MaxModelParamsBytes {
		return fmt.Sprintf("模型参数过大（%d 字节，上限 %d）", len(b), MaxModelParamsBytes)
	}
	return ""
}
