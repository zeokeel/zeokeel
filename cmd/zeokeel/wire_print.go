package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/printtpl"
	"github.com/zeokeel/zeokeel/internal/outbound"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 打印的注入（ADR-087）：PDF 转换服务（平台设置 print.pdf_converter_url，Gotenberg 兼容接口，经出站客户端）、
// 站点地址（模板 link 函数）、单据抬头的公司名称（平台设置 site.name）。

const (
	settingPDFConverter = "print.pdf_converter_url"
	settingSiteName     = "site.name"
	pdfTimeout          = 30 * time.Second
	pdfMaxBytes         = 50 << 20
)

// printDeps 返回 data 的打印依赖。
func (w *wiring) printDeps(env *serveEnv) data.PrintDeps {
	d := data.PrintDeps{
		BaseURL: strings.TrimRight(env.cfg.Server.PublicURL, "/"),
		Company: func(ctx context.Context) string { s, _ := w.settingString(ctx, settingSiteName); return s },
	}
	if env.outbound != nil {
		d.PDF = pdfConverter{client: env.outbound, url: func(ctx context.Context) (string, error) {
			return w.settingString(ctx, settingPDFConverter)
		}}.convert
	}
	return d
}

// settingString 读取字符串类型的平台设置；未设置时返回空串。
func (w *wiring) settingString(ctx context.Context, key string) (string, error) {
	var raw json.RawMessage
	err := w.platformTx(ctx, true, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		raw, err = store.GetSetting(ctx, tx, key)
		if errors.Is(err, store.ErrNotFound) {
			raw, err = nil, nil
		}
		return err
	})
	if err != nil || len(raw) == 0 {
		return "", err
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", nil
	}
	return strings.TrimSpace(s), nil
}

// pdfConverter 调用 Gotenberg 兼容的 HTML → PDF 接口：POST <url>/forms/chromium/convert/html，
// multipart 文件 index.html；纸张与边距由页面的 CSS @page 决定（preferCssPageSize）。
type pdfConverter struct {
	client *outbound.Client
	url    func(ctx context.Context) (string, error)
}

func (p pdfConverter) convert(ctx context.Context, html string, _ printtpl.Paper) ([]byte, error) {
	base, err := p.url(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取 PDF 转换服务设置: %w", err)
	}
	if base == "" {
		return nil, data.ErrPDFNotConfigured
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("files", "index.html")
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(fw, html); err != nil {
		return nil, err
	}
	for k, v := range map[string]string{"preferCssPageSize": "true", "printBackground": "true"} {
		if err := mw.WriteField(k, v); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(base, "/")+"/forms/chromium/convert/html", &body)
	if err != nil {
		return nil, fmt.Errorf("PDF 转换服务地址无效: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := p.client.DoWith(ctx, req, outbound.RequestOptions{Timeout: pdfTimeout, MaxResponseBytes: pdfMaxBytes})
	if err != nil {
		return nil, fmt.Errorf("调用 PDF 转换服务: %w", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取 PDF: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		msg := string(b)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("PDF 转换服务返回 %d：%s", resp.StatusCode, strings.TrimSpace(msg))
	}
	return b, nil
}
