package ilink

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/internal/outbound"
)

// 入站媒体（ADR-477）：图片、文件、视频经 CDN 下载，内容为 AES-128-ECB + PKCS#7 密文。
// 引用结构按官方插件 @tencent-weixin/openclaw-weixin：*_item.media = {encrypt_query_param, aes_key(base64)}；
// 图片另有 image_item.aeskey（32 位十六进制，优先）；文件有 file_item.file_name。
// 下载地址：<CDN>/download?encrypted_query_param=<encrypt_query_param>（GET，不带登录凭据）。

// mediaDownloadTimeout 是单个媒体下载的超时。
const mediaDownloadTimeout = 30 * time.Second

// MediaRef 是一项可下载的媒体。
type MediaRef struct {
	Kind     int    // ItemImage / ItemFile / ItemVideo
	Query    string // encrypt_query_param
	AESKey   string // 16 字节密钥的 base64（DecryptMedia 也接受十六进制串的 base64）
	FileName string // 文件消息的原文件名
}

type cdnMedia struct {
	EncryptQueryParam string `json:"encrypt_query_param"`
	AESKey            string `json:"aes_key"`
}

type mediaItem struct {
	Media    *cdnMedia `json:"media"`
	AESKey   string    `json:"aeskey"`
	FileName string    `json:"file_name"`
}

// mediaRef 解析一项的 CDN 引用；不是媒体或缺少引用时 ok=false。
func (it Item) mediaRef() (MediaRef, bool) {
	var raw json.RawMessage
	switch it.Type {
	case ItemImage:
		raw = it.ImageItem
	case ItemFile:
		raw = it.FileItem
	case ItemVideo:
		raw = it.VideoItem
	default:
		return MediaRef{}, false
	}
	var mi mediaItem
	if len(raw) == 0 || json.Unmarshal(raw, &mi) != nil || mi.Media == nil || strings.TrimSpace(mi.Media.EncryptQueryParam) == "" {
		return MediaRef{}, false
	}
	key := strings.TrimSpace(mi.Media.AESKey)
	if hk := strings.TrimSpace(mi.AESKey); hk != "" {
		if b, err := hex.DecodeString(hk); err == nil && len(b) == 16 {
			key = base64.StdEncoding.EncodeToString(b)
		}
	}
	if key == "" {
		return MediaRef{}, false
	}
	return MediaRef{Kind: it.Type, Query: mi.Media.EncryptQueryParam, AESKey: key, FileName: strings.TrimSpace(mi.FileName)}, true
}

// MediaRefs 返回消息中可下载的图片、文件、视频（按出现顺序）。
func (m Message) MediaRefs() []MediaRef {
	var out []MediaRef
	for _, it := range m.ItemList {
		if r, ok := it.mediaRef(); ok {
			out = append(out, r)
		}
	}
	return out
}

// UnsupportedMedia 返回无法下载的媒体项数：缺少 CDN 引用的图片 / 文件 / 视频，以及没有转写的语音。
func (m Message) UnsupportedMedia() int {
	n := 0
	for _, it := range m.ItemList {
		switch it.Type {
		case ItemImage, ItemFile, ItemVideo:
			if _, ok := it.mediaRef(); !ok {
				n++
			}
		case ItemVoice:
			if it.VoiceItem == nil || strings.TrimSpace(it.VoiceItem.Text) == "" {
				n++
			}
		}
	}
	return n
}

// DownloadMedia 从 CDN 下载并解密一项媒体；明文超过 maxBytes 时报错。cdnBase 为空时用 CDNBaseURL。
func (c *Client) DownloadMedia(ctx context.Context, cdnBase string, ref MediaRef, maxBytes int64) ([]byte, error) {
	if cdnBase == "" {
		cdnBase = CDNBaseURL
	}
	u := strings.TrimRight(cdnBase, "/") + "/download?encrypted_query_param=" + url.QueryEscape(ref.Query)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("构造微信媒体下载请求: %w", err)
	}
	limit := maxBytes + 16 // PKCS#7 最多多一个分组
	resp, err := c.doer.DoWith(ctx, req, outbound.RequestOptions{Timeout: mediaDownloadTimeout, MaxResponseBytes: min(limit+1, outbound.MaxDownloadBytes)})
	if err != nil {
		return nil, fmt.Errorf("下载微信媒体: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &APIError{API: "cdn.download", HTTPStatus: resp.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("读取微信媒体: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("微信媒体超过 %d MB", maxBytes>>20)
	}
	plain, err := DecryptMedia(ref.AESKey, data)
	if err != nil {
		return nil, err
	}
	if int64(len(plain)) > maxBytes {
		return nil, fmt.Errorf("微信媒体超过 %d MB", maxBytes>>20)
	}
	return plain, nil
}
