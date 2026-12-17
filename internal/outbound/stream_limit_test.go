package outbound

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sseServer 以 chunked 方式写出 lines 行，每行一个 SSE data 事件（行长由 lineLen 决定）。
func sseServer(lines, lineLen int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		line := "data: " + strings.Repeat("x", lineLen) + "\n\n"
		for range lines {
			_, _ = io.WriteString(w, line)
		}
	}))
}

func streamGet(t *testing.T, c *Client, url string, ro RequestOptions) ([]byte, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	require.NoError(t, err)
	ro.Stream = true
	resp, err := c.DoWith(context.Background(), req, ro)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func TestStreamLimitIsPerLineNotTotal(t *testing.T) {
	// 3 MB 的 SSE（每行约 200 字节）：非流式超过 1 MB 上限，流式只限制单行
	srv := sseServer(15000, 200)
	defer srv.Close()
	c := newTestClient(t, Options{}, nil, nil)

	b, err := streamGet(t, c, srv.URL, RequestOptions{})
	require.NoError(t, err, "流式响应累计超过 1 MB 但每行都很小，应完整读取")
	assert.Equal(t, 15000*208, len(b))
}

func TestNonStreamStillLimitedTotal(t *testing.T) {
	srv := sseServer(15000, 200)
	defer srv.Close()
	c := newTestClient(t, Options{}, nil, nil)
	resp, err := get(t, c, srv.URL)
	require.NoError(t, err)
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	assert.ErrorIs(t, err, ErrResponseTooLarge, "非流式请求仍受 1 MB 总量限制")
}

func TestStreamLineTooLong(t *testing.T) {
	srv := sseServer(3, 2000)
	defer srv.Close()
	c := newTestClient(t, Options{MaxResponseBytes: 1000}, nil, nil)
	_, err := streamGet(t, c, srv.URL, RequestOptions{})
	require.ErrorIs(t, err, ErrResponseTooLarge)
	var te *ResponseTooLargeError
	require.True(t, errors.As(err, &te))
	assert.True(t, te.Stream)
	assert.Equal(t, int64(1000), te.Limit)
	assert.Contains(t, err.Error(), "单行")

	// 默认单行上限即 1 MB
	assert.Equal(t, int64(DefaultMaxResponseBytes), int64(MaxStreamLineBytes))
}

func TestStreamTotalLimit(t *testing.T) {
	srv := sseServer(100, 100) // 约 10 KB
	defer srv.Close()
	c := newTestClient(t, Options{MaxResponseBytes: 1000}, nil, nil)
	_, err := streamGet(t, c, srv.URL, RequestOptions{MaxStreamTotalBytes: 5000})
	require.ErrorIs(t, err, ErrResponseTooLarge)
	var te *ResponseTooLargeError
	require.True(t, errors.As(err, &te))
	assert.True(t, te.Stream && te.Total)
	assert.Equal(t, int64(5000), te.Limit)
	assert.Contains(t, err.Error(), "总量")

	b, err := streamGet(t, c, srv.URL, RequestOptions{MaxStreamTotalBytes: 20000})
	require.NoError(t, err)
	assert.Equal(t, 100*108, len(b))

	// 默认总量上限 64 MB，且不得超过 MaxDownloadBytes
	assert.Equal(t, int64(64<<20), int64(MaxStreamTotalBytes))
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	_, err = c.DoWith(context.Background(), req, RequestOptions{Stream: true, MaxStreamTotalBytes: MaxDownloadBytes + 1})
	assert.Error(t, err)
}

func TestStreamDeclaredLengthCheckedAgainstTotal(t *testing.T) {
	// 声明了 Content-Length 的流式响应：按总量上限判断，而不是单行上限
	body := bytes.Repeat([]byte("data: x\n\n"), 300) // 2700 字节
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	c := newTestClient(t, Options{MaxResponseBytes: 1000}, nil, nil)
	b, err := streamGet(t, c, srv.URL, RequestOptions{})
	require.NoError(t, err)
	assert.Len(t, b, len(body))
	_, err = streamGet(t, c, srv.URL, RequestOptions{MaxStreamTotalBytes: 2000})
	assert.ErrorIs(t, err, ErrResponseTooLarge)
}
