package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/run"
)

func TestRunServesScript(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	require.NoError(t, os.WriteFile(p, []byte(`{"cases":[{"name":"a","match":"q","turns":[{"text":"脚本回复"}]}]}`), 0o600))
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	run.Go(ctx, "fakellm-main-test", func(ctx context.Context) error {
		done <- runMain(ctx, []string{"-listen", "127.0.0.1:0", "-script", p, "-api-key", "k"}, pw)
		return nil
	}, nil)
	line, err := bufio.NewReader(pr).ReadString('\n')
	require.NoError(t, err)
	url, ok := strings.CutPrefix(strings.TrimSpace(line), "FAKELLM_URL=")
	require.True(t, ok, line)

	req, _ := http.NewRequest("POST", url+"/v1/chat/completions", strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"q"}]}`))
	req.Header.Set("Authorization", "Bearer k")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	assert.Contains(t, string(b), "脚本回复")

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("未退出")
	}
}

func TestRunErrors(t *testing.T) {
	assert.Error(t, runMain(context.Background(), []string{"-script", "/nonexistent.json"}, io.Discard))
	assert.Error(t, runMain(context.Background(), []string{"-bogus"}, io.Discard))
}
