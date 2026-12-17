package main

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/data/printtpl"
	"github.com/zeokeel/zeokeel/internal/outbound"
)

// PDF 转换：Gotenberg 兼容的 POST /forms/chromium/convert/html，HTML 以 index.html 文件上传，按 CSS @page 设置纸张（ADR-087）。
func TestPDFConverter(t *testing.T) {
	var gotPath, gotHTML, prefer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			b, _ := io.ReadAll(p)
			switch {
			case p.FileName() == "index.html":
				gotHTML = string(b)
			case p.FormName() == "preferCssPageSize":
				prefer = string(b)
			}
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.7"))
	}))
	defer srv.Close()
	client, err := outbound.New(outbound.Options{})
	if err != nil {
		t.Fatal(err)
	}
	url := srv.URL + "/"
	conv := pdfConverter{client: client, url: func(context.Context) (string, error) { return url, nil }}
	b, err := conv.convert(context.Background(), "<h1>单据</h1>", printtpl.Paper{Size: "A4"})
	if err != nil || string(b) != "%PDF-1.7" {
		t.Fatalf("convert = %q %v", b, err)
	}
	if gotPath != "/forms/chromium/convert/html" || gotHTML != "<h1>单据</h1>" || prefer != "true" {
		t.Fatalf("path=%q html=%q prefer=%q", gotPath, gotHTML, prefer)
	}
	// 未配置：ErrPDFNotConfigured
	url = ""
	if _, err := conv.convert(context.Background(), "x", printtpl.Paper{}); !errors.Is(err, data.ErrPDFNotConfigured) {
		t.Fatalf("未配置：%v", err)
	}
	// 服务返回错误状态
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "chromium failed", http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	url = bad.URL
	if _, err := conv.convert(context.Background(), "x", printtpl.Paper{}); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("错误状态：%v", err)
	}
}
