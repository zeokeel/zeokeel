package fakeserve

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/run"
)

func TestServeAnnouncesAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	done := make(chan error, 1)
	run.Go(ctx, "fakeserve-test", func(ctx context.Context) error {
		done <- Serve(ctx, "127.0.0.1:0", "DEMO_URL", h, pw)
		pw.Close()
		return nil
	}, nil)

	line, err := bufio.NewReader(pr).ReadString('\n')
	require.NoError(t, err)
	url, ok := strings.CutPrefix(strings.TrimSpace(line), "DEMO_URL=")
	require.True(t, ok, line)
	assert.True(t, strings.HasPrefix(url, "http://127.0.0.1:"), url)

	resp, err := http.Get(url + "/x")
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, "ok", string(b))

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("取消后没有退出")
	}
}

func TestServeBadAddr(t *testing.T) {
	err := Serve(context.Background(), "256.0.0.1:x", "X", http.NotFoundHandler(), io.Discard)
	assert.Error(t, err)
}
