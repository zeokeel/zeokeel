// Port of DSH packages/client/file-upload/src/http-route.ts.
//
// Authenticated raw-byte upload route registered on the Connection fetch
// registry. A `mediaType` query parameter stages the body as a prompt image;
// without it the body is stored verbatim.

package fileupload

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/zeokeel/zeokeel/packages/api/gateway"
	"github.com/zeokeel/zeokeel/packages/client/connection"
)

type httpFailure struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details"`
}

type httpResult struct {
	OK    bool         `json:"ok"`
	Value any          `json:"value,omitempty"`
	Error *httpFailure `json:"error,omitempty"`
}

func textResponse(status int, body string) *connection.Response {
	header := http.Header{}
	header.Set("content-type", "text/plain;charset=UTF-8")
	return &connection.Response{Status: status, Header: header, Body: strings.NewReader(body)}
}

// HandleFileUploadHTTP handles one authenticated raw-byte upload; after
// request validation the JSON result uses HTTP status 200.
func HandleFileUploadHTTP(service *FileUploads, request *http.Request) *connection.Response {
	if request.Method != http.MethodPost {
		header := http.Header{}
		header.Set("allow", "POST")
		return &connection.Response{Status: http.StatusMethodNotAllowed, Header: header}
	}
	mediaType := strings.ToLower(strings.TrimSpace(strings.SplitN(request.Header.Get("content-type"), ";", 2)[0]))
	if mediaType != "application/octet-stream" {
		return textResponse(http.StatusUnsupportedMediaType, "content type must be application/octet-stream")
	}
	query := request.URL.Query()
	sessionID := query.Get("sessionId")
	if sessionID == "" {
		return textResponse(http.StatusBadRequest, "sessionId is required")
	}
	upload := StreamUpload{SessionID: sessionID, Data: request.Body, Signal: request.Context()}
	if query.Has("name") {
		name := query.Get("name")
		upload.Name = &name
	}
	var result httpResult
	var value any
	var err error
	if query.Has("mediaType") {
		value, err = service.UploadImageStream(upload, query.Get("mediaType"))
	} else {
		value, err = service.UploadStream(upload)
	}
	if err == nil {
		result = httpResult{OK: true, Value: value}
	} else if failure := gateway.RemoteErrorOf(err); failure != nil {
		var details any = failure.Details
		if failure.Details == nil {
			details = map[string]any{}
		}
		result = httpResult{Error: &httpFailure{failure.Code, failure.Message, details}}
	} else {
		result = httpResult{Error: &httpFailure{"gateway/internal", err.Error(), map[string]any{}}}
	}
	encoded, _ := json.Marshal(result)
	header := http.Header{}
	header.Set("content-type", "application/json; charset=utf-8")
	header.Set("cache-control", "no-store")
	return &connection.Response{Status: http.StatusOK, Header: header, Body: strings.NewReader(string(encoded))}
}
