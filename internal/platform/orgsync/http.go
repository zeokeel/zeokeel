// Package orgsync 实现组织同步（规格第 9.4 节）：企业微信、钉钉通讯录适配器（platform.DirectorySource），
// 按 "外部系统为准" 写入平台部门与人员（经本包定义的 Writer 接口，由 cmd/zeokeel 用 platform 根包的写函数适配），
// idp.sync 任务处理器与定时入口。本包 import platform 根包的类型；platform 根包不得 import 本包（循环）。
package orgsync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/zeokeel/zeokeel/internal/outbound"
)

// MaxDirectoryResponseBytes 是通讯录列表类响应的上限（第 9.4.1 节）。
const MaxDirectoryResponseBytes = 16 << 20

// callJSON 发送请求（body 非 nil 时 POST JSON），要求 2xx，并把响应解码到 out。
func callJSON(ctx context.Context, c *outbound.Client, method, url string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return fmt.Errorf("构造请求: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.DoWith(ctx, req, outbound.RequestOptions{MaxResponseBytes: MaxDirectoryResponseBytes})
	if err != nil {
		return fmt.Errorf("请求 %s: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("读取 %s 的响应: %w", req.URL.Path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s 返回 HTTP %d: %s", req.URL.Path, resp.StatusCode, truncate(b, 200))
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("解析 %s 的响应: %w", req.URL.Path, err)
	}
	return nil
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		b = b[:n]
	}
	return string(b)
}

// apiError 是企业微信、钉钉旧版接口的 errcode / errmsg。
type apiError struct {
	ErrCode int    `json:"errcode"`
	ErrMsg  string `json:"errmsg"`
}

func (e apiError) check(api string) error {
	if e.ErrCode != 0 {
		return fmt.Errorf("%s 返回错误 %d: %s", api, e.ErrCode, e.ErrMsg)
	}
	return nil
}
