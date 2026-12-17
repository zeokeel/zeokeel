package platform

import (
	"strings"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// agentConnectURL 取外部工具 "尚未授权" 错误中的直达地址（federation 在 Details.connectUrl 中给出，第 10.14.4 节）。
// 只接受站内 /me/connections 地址，防止外部内容注入任意链接。
func agentConnectURL(ce *contract.Error) string {
	if ce == nil || ce.Details == nil {
		return ""
	}
	u, _ := ce.Details["connectUrl"].(string)
	if !strings.HasPrefix(u, "/me/connections") || strings.ContainsAny(u, " \n\r\t\"<>") {
		return ""
	}
	return u
}
