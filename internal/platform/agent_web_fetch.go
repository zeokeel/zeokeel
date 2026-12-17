package platform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"

	"github.com/zeokeel/zeokeel/internal/brand"
)

// 网页读取（第 21.8.6 节，ADR-272）：按用户决定**不限制目标地址**（含内网、私有网段与环回，ADR-027 客户内网不设防），
// 在平台进程内用 net/http 直连，不经沙箱出网代理；遵从部署的 HTTP_PROXY / HTTPS_PROXY / NO_PROXY。
// 只允许 http/https，重定向 ≤ 5 次，超时与响应体上限由管理员配置；不带任何凭据。

const (
	webFetchMaxRedirects    = 5
	webFetchDefaultTimeout  = 20
	webFetchMaxTimeout      = 120
	webFetchDefaultMaxBytes = 5 << 20
	webFetchMinMaxBytes     = 64 << 10
	webFetchMaxMaxBytes     = 50 << 20
	webFetchDefaultLength   = 20000
	webFetchMinLength       = 1000
	webFetchMaxLength       = 50000
)

// webFetchPage 是一次抓取的结果（Text 为转换后的全文，分页由调用方切片）。
type webFetchPage struct {
	URL         string
	Status      int
	ContentType string
	Title       string
	Text        string
	Binary      bool
	Size        int64
	Truncated   bool
}

// newWebHTTPClient 返回联网工具用的客户端：遵从代理环境变量、重定向上限 5 次、无 Cookie。
func newWebHTTPClient(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = http.ProxyFromEnvironment
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > webFetchMaxRedirects {
				return fmt.Errorf("重定向超过 %d 次", webFetchMaxRedirects)
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("重定向到了不支持的协议 %s", req.URL.Scheme)
			}
			return nil
		},
	}
}

// webFetchParseURL 只接受 http/https 的完整地址。
func webFetchParseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, errors.New("网址格式不正确，请给出 http:// 或 https:// 开头的完整地址")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("只支持 http 与 https 网址，不支持 %s", u.Scheme)
	}
	return u, nil
}

// webFetch 抓取 rawURL 并转换为可读文本；maxBytes 为响应体上限（超出截断并标记 Truncated）。
func webFetch(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) (*webFetchPage, error) {
	u, err := webFetchParseURL(rawURL)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = webFetchDefaultMaxBytes
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("网址格式不正确: %w", err)
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; "+brand.UserAgent+")")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/json,text/plain;q=0.9,*/*;q=0.5")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.6")
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		switch {
		case errors.As(err, &ue) && ue.Timeout():
			return nil, errors.New("网页在限定时间内没有响应，请稍后重试")
		case strings.Contains(err.Error(), "重定向"):
			return nil, fmt.Errorf("网页重定向次数过多（上限 %d 次）或跳转到了不支持的地址", webFetchMaxRedirects)
		}
		return nil, fmt.Errorf("连不上 %s：%s", u.Host, webFetchNetReason(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("读取网页内容失败: %w", err)
	}
	p := &webFetchPage{URL: resp.Request.URL.String(), Status: resp.StatusCode, Size: int64(len(body))}
	if int64(len(body)) > maxBytes {
		body, p.Truncated, p.Size = body[:maxBytes], true, maxBytes
	}
	ct := resp.Header.Get("Content-Type")
	media, _, _ := mime.ParseMediaType(ct)
	if media == "" {
		media = strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(body), ";")[0]))
	}
	p.ContentType = media
	switch {
	case media == "text/html" || media == "application/xhtml+xml":
		p.Title, p.Text = htmlToMarkdown(webDecode(body, ct), resp.Request.URL)
	case webFetchIsText(media):
		p.Text = string(webDecode(body, ct))
	default:
		p.Binary = true
		if resp.ContentLength > 0 && !p.Truncated {
			p.Size = resp.ContentLength
		}
	}
	return p, nil
}

func webFetchIsText(media string) bool {
	return strings.HasPrefix(media, "text/") || media == "application/json" || strings.HasSuffix(media, "+json") ||
		media == "application/xml" || strings.HasSuffix(media, "+xml") || media == "application/javascript" ||
		media == "application/x-ndjson" || media == "application/yaml" || media == "application/x-yaml"
}

// webDecode 按响应头、<meta> 与 BOM 判定编码（UTF-8、GBK、GB18030、Big5 等）转为 UTF-8。
func webDecode(body []byte, contentType string) []byte {
	if utf8.Valid(body) && !strings.Contains(strings.ToLower(contentType), "charset=") && !bytes.Contains(bytes.ToLower(body[:min(len(body), 2048)]), []byte("charset")) {
		return body
	}
	enc, name, _ := charset.DetermineEncoding(body, contentType)
	if enc == nil || name == "utf-8" {
		return body
	}
	out, err := enc.NewDecoder().Bytes(body)
	if err != nil {
		return body
	}
	return out
}

func webFetchNetReason(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "no such host"):
		return "域名无法解析"
	case strings.Contains(s, "connection refused"):
		return "连接被拒绝"
	case strings.Contains(s, "certificate"):
		return "证书校验失败"
	}
	return "网络错误"
}

// webPageSlice 按字符切出 [offset, offset+length)，返回下一页偏移（没有下一页时为 0）与总字符数。
func webPageSlice(text string, offset, length int) (string, int, int) {
	rs := []rune(text)
	total := len(rs)
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return "", 0, total
	}
	end := min(offset+length, total)
	next := 0
	if end < total {
		next = end
	}
	return string(rs[offset:end]), next, total
}
