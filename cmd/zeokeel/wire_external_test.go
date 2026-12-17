package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/httpapi"
	"github.com/zeokeel/zeokeel/internal/workflow"
)

type fakeExternalEngine struct {
	env  contract.Env
	req  workflow.InboundRequest
	last string
}

func (f *fakeExternalEngine) ReceiveInbound(_ context.Context, env contract.Env, app, name string, r workflow.InboundRequest) (workflow.InboundResult, error) {
	f.env, f.req, f.last = env, r, app+"/"+name
	return workflow.InboundResult{Status: 202, Body: map[string]any{"eventId": "e1"}}, nil
}
func (f *fakeExternalEngine) PublicFormInfo(_ context.Context, app, form, ip string) (map[string]any, error) {
	f.last = "info:" + app + "/" + form + "@" + ip
	return map[string]any{"title": "报修"}, nil
}
func (f *fakeExternalEngine) PublicCode(_ context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error) {
	f.last = "code:" + string(raw)
	return map[string]any{}, nil
}
func (f *fakeExternalEngine) PublicUpload(_ context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error) {
	f.last = "upload:" + string(raw)
	return map[string]any{}, nil
}
func (f *fakeExternalEngine) PublicSubmit(_ context.Context, app, form string, raw json.RawMessage, ip string) (map[string]any, error) {
	f.last = "submit:" + string(raw)
	return map[string]any{"recordId": "r1"}, nil
}
func (f *fakeExternalEngine) PublicStatus(_ context.Context, tok, ip string) (map[string]any, error) {
	f.last = "status:" + tok
	return map[string]any{}, nil
}

func TestExternalAdapter(t *testing.T) {
	f := &fakeExternalEngine{}
	h, err := httpapi.NewExternal(httpapi.ExternalOptions{Backend: externalAdapter{f}, TrustedProxies: parsePrefixes([]string{"10.0.0.0/8", "127.0.0.1", "bad"})})
	require.NoError(t, err)
	r := httptest.NewRequest("POST", "/hooks/itsm/mail_in/test", strings.NewReader("raw"))
	r.Header.Set("Content-Type", "message/rfc822")
	r.Header.Set("X-Token", "t")
	r.RemoteAddr = "127.0.0.1:9"
	r.Header.Set("X-Forwarded-For", "198.51.100.4")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	assert.Equal(t, 202, w.Code)
	assert.JSONEq(t, `{"eventId":"e1"}`, w.Body.String())
	assert.Equal(t, contract.EnvTest, f.env)
	assert.Equal(t, "itsm/mail_in", f.last)
	assert.Equal(t, "198.51.100.4", f.req.RemoteIP)
	assert.Equal(t, "t", f.req.Headers["x-token"])
	assert.Equal(t, "message/rfc822", f.req.ContentType)
	assert.Equal(t, "raw", string(f.req.Body))

	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/api/public/forms/itsm/repair", strings.NewReader(`{"values":{}}`)))
	assert.Equal(t, 200, w.Code)
	assert.Equal(t, `submit:{"values":{}}`, f.last)
	assert.Len(t, parsePrefixes([]string{"10.0.0.0/8", "127.0.0.1", "bad"}), 2)
}
