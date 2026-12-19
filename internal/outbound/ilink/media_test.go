package ilink_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/zeokeel/zeokeel/internal/outbound/ilink"
)

// 入站媒体（ADR-477）：解析 image_item / file_item / video_item 的 CDN 引用，下载并解密。

func TestItemMedia(t *testing.T) {
	key := []byte("0123456789abcdef")
	var m ilink.Message
	raw := `{"item_list":[
 {"type":1,"text_item":{"text":"看看这个"}},
 {"type":2,"image_item":{"media":{"encrypt_query_param":"img-q","aes_key":"ignored"},"aeskey":"` + hex.EncodeToString(key) + `"}},
 {"type":4,"file_item":{"media":{"encrypt_query_param":"file-q","aes_key":"` + base64.StdEncoding.EncodeToString(key) + `"},"file_name":"合同.pdf","len":"1234"}},
 {"type":5,"video_item":{"media":{"encrypt_query_param":"v-q","aes_key":"` + base64.StdEncoding.EncodeToString(key) + `"}}},
 {"type":2,"image_item":{}},
 {"type":3,"voice_item":{"text":""}}]}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	refs := m.MediaRefs()
	if len(refs) != 3 {
		t.Fatalf("媒体项 = %+v", refs)
	}
	if refs[0].Kind != ilink.ItemImage || refs[0].Query != "img-q" || refs[0].AESKey != base64.StdEncoding.EncodeToString(key) {
		t.Fatalf("图片 = %+v（aeskey 十六进制优先）", refs[0])
	}
	if refs[1].Kind != ilink.ItemFile || refs[1].FileName != "合同.pdf" || refs[1].Query != "file-q" {
		t.Fatalf("文件 = %+v", refs[1])
	}
	if refs[2].Kind != ilink.ItemVideo || refs[2].Query != "v-q" {
		t.Fatalf("视频 = %+v", refs[2])
	}
	if got := m.UnsupportedMedia(); got != 2 {
		t.Fatalf("无法下载的媒体数 = %d，want 2（缺 CDN 引用的图片 + 没有转写的语音）", got)
	}
}

func TestDownloadMedia(t *testing.T) {
	key := []byte("0123456789abcdef")
	plain := bytes.Repeat([]byte("图片字节"), 100)
	ct := encryptECB(t, key, plain)
	var gotQuery string
	c, base := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/download" {
			t.Errorf("请求 = %s %s", r.Method, r.URL.Path)
		}
		gotQuery = r.URL.Query().Get("encrypted_query_param")
		_, _ = w.Write(ct)
	}))
	ref := ilink.MediaRef{Kind: ilink.ItemImage, Query: "a=b&c", AESKey: base64.StdEncoding.EncodeToString(key)}
	got, err := c.DownloadMedia(context.Background(), base, ref, 1<<20)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("下载 = %d 字节 %v", len(got), err)
	}
	if gotQuery != "a=b&c" {
		t.Fatalf("encrypted_query_param = %q", gotQuery)
	}
	// 超过上限
	if _, err := c.DownloadMedia(context.Background(), base, ref, 100); err == nil {
		t.Fatal("超过上限应报错")
	}
	// CDN 返回错误状态
	c2, base2 := newClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	if _, err := c2.DownloadMedia(context.Background(), base2, ref, 1<<20); err == nil {
		t.Fatal("HTTP 403 应报错")
	}
}
