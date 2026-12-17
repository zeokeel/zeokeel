package main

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

func TestRunRecords(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	run.Go(ctx, "extsink-main-test", func(ctx context.Context) error {
		done <- runMain(ctx, []string{"-listen", "127.0.0.1:0", "-status", "201"}, pw)
		return nil
	}, nil)
	line, err := bufio.NewReader(pr).ReadString('\n')
	require.NoError(t, err)
	url, ok := strings.CutPrefix(strings.TrimSpace(line), "EXTSINK_URL=")
	require.True(t, ok, line)

	resp, err := http.Post(url+"/hook", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, 201, resp.StatusCode)
	g, err := http.Get(url + "/_sink/requests")
	require.NoError(t, err)
	b, _ := io.ReadAll(g.Body)
	g.Body.Close()
	assert.Contains(t, string(b), `"/hook"`)

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("未退出")
	}
}

func TestRunBadFlag(t *testing.T) {
	assert.Error(t, runMain(context.Background(), []string{"-bogus"}, io.Discard))
}
