package contract

import (
	"fmt"
	"net/url"
)

// ValidateEgressProxyURL 校验可配置的沙箱出口代理地址（第 16.6、15.1.2 节）：
// 仅 http/https；不允许 userinfo/query/fragment；路径为空或 "/"。
// 该值会进入命令环境变量与启动日志/doctor 展示，拒绝畸形值与凭据（代理认证不经此字段）。
// config.validEgressProxyURL 与 platform.ValidateEgressProxyURL 共用这一份实现（此前两处规则相同、文案不同）。
func ValidateEgressProxyURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("代理地址非法: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("代理地址仅支持 http/https，当前 %q", raw)
	}
	if u.Host == "" {
		return fmt.Errorf("代理地址缺少主机: %q", raw)
	}
	if u.User != nil {
		return fmt.Errorf("代理地址不得包含用户信息/凭据（代理认证不经此配置）: %q", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("代理地址不得包含查询串/片段: %q", raw)
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("代理地址不得包含路径: %q", raw)
	}
	return nil
}

// ChunkStrings 把 xs 切分为每段至多 n 个（n<=0 时返回 nil）。
// outbound/imapi（按平台收件人上限分批）与 workflow（按渠道接收上限分批）共用这一份实现。
func ChunkStrings(xs []string, n int) [][]string {
	if n <= 0 {
		return nil
	}
	var out [][]string
	for len(xs) > n {
		out = append(out, xs[:n])
		xs = xs[n:]
	}
	if len(xs) > 0 {
		out = append(out, xs)
	}
	return out
}
