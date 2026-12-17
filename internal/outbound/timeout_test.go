package outbound

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 总超时（读取响应体期间或收到响应头之前）返回 *TimeoutError（errors.Is ErrTimeout），带生效的上限；
// 空闲超时仍为 ErrIdleTimeout，不是 ErrTimeout；调用方取消也不是 ErrTimeout。
func TestTotalTimeoutError(t *testing.T) {
	short := newTestClient(t, Options{MaxStreamTimeout: 150 * time.Millisecond}, nil, nil)

	// 读取响应体期间
	slow := trickle(50*time.Millisecond, 100)
	defer slow.Close()
	req, _ := http.NewRequest(http.MethodGet, slow.URL, nil)
	resp, err := short.DoWith(context.Background(), req, RequestOptions{Stream: true, IdleTimeout: time.Second})
	require.NoError(t, err)
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.ErrorIs(t, err, ErrTimeout)
	var te *TimeoutError
	require.ErrorAs(t, err, &te)
	assert.Equal(t, 150*time.Millisecond, te.Limit)
	assert.True(t, te.Stream)
	assert.NotErrorIs(t, err, ErrIdleTimeout)

	// 收到响应头之前
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer hang.Close()
	req, _ = http.NewRequest(http.MethodGet, hang.URL, nil)
	_, err = short.DoWith(context.Background(), req, RequestOptions{Stream: true})
	require.ErrorAs(t, err, &te)
	assert.Equal(t, 150*time.Millisecond, te.Limit)

	// 空闲超时不是总超时
	idle := trickle(2*time.Second, 1)
	defer idle.Close()
	long := newTestClient(t, Options{MaxStreamTimeout: time.Minute}, nil, nil)
	req, _ = http.NewRequest(http.MethodGet, idle.URL, nil)
	resp, err = long.DoWith(context.Background(), req, RequestOptions{Stream: true, IdleTimeout: 100 * time.Millisecond})
	require.NoError(t, err)
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.ErrorIs(t, err, ErrIdleTimeout)
	assert.NotErrorIs(t, err, ErrTimeout)

	// 调用方取消不是总超时
	ctx, cancel := context.WithCancel(context.Background())
	req, _ = http.NewRequest(http.MethodGet, slow.URL, nil)
	resp, err = long.DoWith(ctx, req, RequestOptions{Stream: true})
	require.NoError(t, err)
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrTimeout), "%v", err)
}
