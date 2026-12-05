// Port of DSH packages/llm/llm-deepseek/tests/files-api.spec.ts against an
// httptest Files endpoint.

package llmdeepseek

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func fileJSON(overrides map[string]any) map[string]any {
	out := map[string]any{"id": "file-api-one", "type": "file", "size_bytes": 3, "created_at": "2023-11-14T22:13:20.000Z", "filename": "image.png", "mime_type": "image/png"}
	for k, v := range overrides {
		out[k] = v
	}
	return out
}

func filesServer(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	return server.URL
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func upload(client *DeepSeekFilesClient, seconds float64) (DeepSeekFileObject, error) {
	return client.Upload(context.Background(), FileUpload{Data: []byte{1, 2, 3}, MediaType: "image/png", Filename: "image.png", ExpiresAfterSeconds: seconds})
}

func TestFilesUploadMultipartWithAttributionAndExpiry(t *testing.T) {
	base := filesServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/custom/route/v1/files" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		for key, want := range map[string]string{"x-api-key": "key", "anthropic-version": "2023-06-01", "anthropic-beta": "files-api-2025-04-14"} {
			if got := r.Header.Get(key); got != want {
				t.Errorf("%s = %q", key, got)
			}
		}
		if r.Header.Get("authorization") != "" || !strings.HasPrefix(r.Header.Get("user-agent"), "deepseek-harness/") {
			t.Errorf("headers %v", r.Header)
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		if r.FormValue("purpose") != "" || r.FormValue("expires_after[anchor]") != "created_at" || r.FormValue("expires_after[seconds]") != "604800" {
			t.Errorf("form %v", r.MultipartForm.Value)
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
		} else {
			data, _ := io.ReadAll(file)
			if len(data) != 3 || header.Filename != "image.png" || header.Header.Get("Content-Type") != "image/png" {
				t.Errorf("file %v %v", data, header.Header)
			}
		}
		writeJSON(w, 200, fileJSON(nil))
	})
	client := NewDeepSeekFilesClient(FilesClientOptions{BaseURL: base + "/custom/route///", Headers: map[string]string{"x-api-key": "key"}})
	uploaded, err := upload(client, 604_800)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(uploaded, DeepSeekFileObject{ID: "file-api-one", Bytes: 3, CreatedAt: 1_700_000_000, Filename: "image.png", ExpiresAt: ptr(1_700_604_800.0)}) {
		t.Fatalf("%+v", uploaded)
	}
}

func TestFilesEndpointResolution(t *testing.T) {
	for _, c := range [][2]string{{"/anthropic/v1", "/anthropic/v1/files"}, {"/v1beta/", "/v1beta/v1/files"}} {
		var got string
		base := filesServer(t, func(w http.ResponseWriter, r *http.Request) { got = r.URL.Path; writeJSON(w, 200, fileJSON(nil)) })
		if _, err := upload(NewDeepSeekFilesClient(FilesClientOptions{BaseURL: base + c[0], Headers: map[string]string{"x-api-key": "key"}}), 3_600); err != nil {
			t.Fatal(err)
		}
		if got != c[1] {
			t.Fatalf("%s: %s", c[0], got)
		}
	}
}

func TestFilesListRetrieveDelete(t *testing.T) {
	base := filesServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			if r.URL.Query().Get("after_id") != "file-before" || r.URL.Query().Get("limit") != "1000" {
				t.Errorf("query %s", r.URL.RawQuery)
			}
			writeJSON(w, 200, map[string]any{"data": []any{fileJSON(nil)}, "first_id": "file-api-one", "last_id": "file-api-one", "has_more": false})
			return
		}
		if r.URL.Path != "/anthropic/v1/files/file-api-one" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Method == http.MethodDelete {
			writeJSON(w, 200, map[string]any{"id": "file-api-one", "type": "file_deleted"})
			return
		}
		writeJSON(w, 200, fileJSON(nil))
	})
	client := NewDeepSeekFilesClient(FilesClientOptions{BaseURL: base + "/anthropic", Headers: map[string]string{"x-api-key": "key"}})
	page, err := client.List(context.Background(), FileListOptions{After: ptr(DeepSeekFileID("file-before")), Limit: ptr(1000)})
	if err != nil || len(page.Data) != 1 || page.Data[0].Bytes != 3 || page.HasMore || page.FirstID == nil || *page.FirstID != "file-api-one" {
		t.Fatalf("%+v %v", page, err)
	}
	if file, err := client.Retrieve(context.Background(), "file-api-one"); err != nil || file.ID != "file-api-one" || file.ExpiresAt != nil {
		t.Fatalf("%+v %v", file, err)
	}
	if err := client.Delete(context.Background(), "file-api-one"); err != nil {
		t.Fatal(err)
	}
}

func TestFilesListCursors(t *testing.T) {
	respond := func(body string) *DeepSeekFilesClient {
		base := filesServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
		return NewDeepSeekFilesClient(FilesClientOptions{BaseURL: base, Headers: map[string]string{"x-api-key": "key"}})
	}
	page, err := respond(`{"data":[],"first_id":null,"last_id":null,"has_more":false}`).List(context.Background(), FileListOptions{})
	if err != nil || len(page.Data) != 0 || page.FirstID != nil || page.LastID != nil {
		t.Fatalf("%+v %v", page, err)
	}
	for _, cursor := range []string{"first_id", "last_id"} {
		body := `{"data":[],"first_id":null,"last_id":null,"has_more":false}`
		body = strings.Replace(body, `"`+cursor+`":null`, `"`+cursor+`":1`, 1)
		_, err := respond(body).List(context.Background(), FileListOptions{})
		wantCode(t, err, "INVALID_RESPONSE")
	}
	for _, invalid := range []any{nil, []any{}, fileJSON(map[string]any{"type": "wrong"}), fileJSON(map[string]any{"mime_type": nil}),
		fileJSON(map[string]any{"created_at": "invalid"}), fileJSON(map[string]any{"created_at": 123})} {
		encoded, _ := json.Marshal(invalid)
		_, err := respond(string(encoded)).Retrieve(context.Background(), "file-api-one")
		wantCode(t, err, "INVALID_RESPONSE")
	}
	_, err = respond(`{"id":"other","type":"file_deleted"}`).Retrieve(context.Background(), "file-api-one")
	if err == nil {
		t.Fatal("accepted")
	}
	if err := respond(`{"id":"other","type":"file_deleted"}`).Delete(context.Background(), "file-api-one"); err == nil {
		t.Fatal("deletion of a different identity accepted")
	}
}

func TestFilesErrors(t *testing.T) {
	quota := filesServer(t, func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 400, map[string]any{"error": map[string]any{"message": "user storage quota exceeded", "type": "invalid_request_error", "code": "file_quota"}})
	})
	_, err := upload(NewDeepSeekFilesClient(FilesClientOptions{BaseURL: quota, Headers: map[string]string{"x-api-key": "key"}}), 3_600)
	if !IsFilesQuotaError(err) || IsFilesQuotaError(errors.New("storage quota")) {
		t.Fatal(err)
	}
	for _, c := range []struct {
		status int
		code   string
	}{{401, "AUTH"}, {403, "AUTH"}, {429, "RATE_LIMIT"}, {500, "SERVER"}, {400, "FILES_API"}} {
		base := filesServer(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, "not-json")
		})
		_, err := NewDeepSeekFilesClient(FilesClientOptions{BaseURL: base, Headers: map[string]string{"x-api-key": "key"}}).Retrieve(context.Background(), "missing")
		var files *DeepSeekFilesError
		if !errors.As(err, &files) || files.Code != c.code || files.Detail != "" || files.Name != "DeepSeekFilesError" {
			t.Fatalf("%d: %v", c.status, err)
		}
	}
	var redirected bool
	target := filesServer(t, func(w http.ResponseWriter, _ *http.Request) { redirected = true })
	source := filesServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("location", target+"/v1/files")
		w.WriteHeader(307)
	})
	if _, err := upload(NewDeepSeekFilesClient(FilesClientOptions{BaseURL: source, Headers: map[string]string{"x-api-key": "key"}}), 3_600); err == nil || redirected {
		t.Fatal("redirect followed", err)
	}
	big := NewDeepSeekFilesClient(FilesClientOptions{BaseURL: "http://127.0.0.1:1", HTTPClient: doerFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("transport reached")
		return nil, nil
	})})
	_, err = big.Upload(context.Background(), FileUpload{Data: make([]byte, MaxFileUploadBytes+1), MediaType: "image/png", Filename: "x.png", ExpiresAfterSeconds: 3_600})
	if err == nil {
		t.Fatal("oversized upload accepted")
	}
}
