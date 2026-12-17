package extsink

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordsEveryRequest(t *testing.T) {
	s := Start(t, Options{})
	req, _ := http.NewRequest("POST", s.URL+"/hooks/erp?token=abc", strings.NewReader(`{"event":"created"}`))
	req.Header.Set("X-Signature", "sig")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	assert.JSONEq(t, `{"ok":true}`, string(b))

	resp, err = http.Get(s.URL + "/api/status")
	require.NoError(t, err)
	resp.Body.Close()

	reqs := s.Requests()
	require.Len(t, reqs, 2)
	assert.Equal(t, "POST", reqs[0].Method)
	assert.Equal(t, "/hooks/erp", reqs[0].Path)
	assert.Equal(t, "token=abc", reqs[0].Query)
	assert.Equal(t, `{"event":"created"}`, reqs[0].Body)
	assert.Equal(t, "sig", reqs[0].Header.Get("X-Signature"))
	assert.Equal(t, "GET", reqs[1].Method)
	assert.Equal(t, 2, s.Count())

	s.Reset()
	assert.Zero(t, s.Count())
}

func TestCustomResponse(t *testing.T) {
	s := Start(t, Options{Status: 202, Body: `{"accepted":1}`})
	resp, err := http.Post(s.URL+"/x", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, 202, resp.StatusCode)
	assert.Equal(t, `{"accepted":1}`, string(b))
}

// 控制接口不计入记录（Playwright 通过它断言 "零请求"）。
func TestControlAPI(t *testing.T) {
	s := Start(t, Options{})
	resp, err := http.Post(s.URL+"/anything", "text/plain", strings.NewReader("hi"))
	require.NoError(t, err)
	resp.Body.Close()

	g, err := http.Get(s.URL + "/_sink/requests")
	require.NoError(t, err)
	var reqs []Request
	require.NoError(t, json.NewDecoder(g.Body).Decode(&reqs))
	g.Body.Close()
	require.Len(t, reqs, 1)
	assert.Equal(t, "hi", reqs[0].Body)

	h, err := http.Get(s.URL + "/_sink/healthz")
	require.NoError(t, err)
	h.Body.Close()
	assert.Equal(t, 200, h.StatusCode)

	r, err := http.Post(s.URL+"/_sink/reset", "", nil)
	require.NoError(t, err)
	r.Body.Close()
	assert.Equal(t, http.StatusNoContent, r.StatusCode)
	assert.Zero(t, s.Count(), "控制接口本身不记录")
}

func TestBodyTruncated(t *testing.T) {
	s := Start(t, Options{})
	resp, err := http.Post(s.URL+"/big", "text/plain", strings.NewReader(strings.Repeat("a", maxBody+100)))
	require.NoError(t, err)
	resp.Body.Close()
	assert.Len(t, s.Requests()[0].Body, maxBody)
}
