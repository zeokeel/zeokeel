package federation

import (
	"context"
	"net/url"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 数据出境明示（第 20.4.3 节 "数据出境"，ADR-476）。
//
// 外部服务工具的每次调用都把参数发给外部服务，因此一律 egress = true，目标主机按调用地址推导：
// MCP 取端点 URL 的主机；OpenAPI 取登记的 baseUrl，未登记时取文档给出的基地址（与 invokeExternal 一致）。
// 不提供管理员改标记：调用本身就是出网，标成 false 只会误导确认人。

// toolEgress 返回工具是否会把数据发往外部（恒为 true）与目标主机（含端口；地址无法解析时为空）。
func toolEgress(srv serverRef, def ToolDef) (bool, string) {
	target := srv.URL
	if def.HTTP != nil {
		target = srv.BaseURL
		if target == "" {
			target = def.HTTP.Base
		}
	}
	u, err := url.Parse(target)
	if err != nil {
		return true, ""
	}
	return true, u.Host
}

// egressPreview 是确认卡摘要："会发送数据到 <主机>（外部服务 <名称>）"。
func egressPreview(title, host string) string {
	if host == "" {
		return "会发送数据到外部服务 " + title
	}
	return "会发送数据到 " + host + "（外部服务 " + title + "）"
}

// egressDryRun 为外部工具生成确认预览（registry 只在需要确认时调用，第 10.6 节）。
func egressDryRun(srv serverRef, def ToolDef) func(ctx context.Context, call *contract.Call) (string, error) {
	_, host := toolEgress(srv, def)
	preview := egressPreview(srv.Title, host)
	return func(context.Context, *contract.Call) (string, error) { return preview, nil }
}
