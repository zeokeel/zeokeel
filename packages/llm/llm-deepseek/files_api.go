// Port of DSH packages/llm/llm-deepseek/src/files-api.ts.
//
// DeepSeek Files API transport.

package llmdeepseek

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

const (
	// MinFileExpirySeconds is the minimum provider-supported file lifetime.
	MinFileExpirySeconds = 3_600
	// MaxFileExpirySeconds is the maximum provider-supported file lifetime.
	MaxFileExpirySeconds = 2_592_000
	// MaxFileUploadBytes is the maximum Files API upload size.
	MaxFileUploadBytes = 128 * 1024 * 1024
	// MaxStoredFileCount is the current per-key file-count quota.
	MaxStoredFileCount = 10_000
	// MaxStoredFileBytes is the current per-key storage quota.
	MaxStoredFileBytes = 25 * 1024 * 1024 * 1024
)

// DeepSeekFileObject is validated provider file metadata. Times are Unix
// seconds.
type DeepSeekFileObject struct {
	ID        DeepSeekFileID
	Bytes     float64
	CreatedAt float64
	Filename  string
	// ExpiresAt is the upload-time reuse deadline; list and retrieve omit it.
	ExpiresAt *float64
}

// DeepSeekFilePage is one page returned by `GET /files`.
type DeepSeekFilePage struct {
	Data    []DeepSeekFileObject
	FirstID *DeepSeekFileID
	LastID  *DeepSeekFileID
	HasMore bool
}

// DeepSeekFilesError is a Files API operation failure with its HTTP status
// retained for recovery policy.
type DeepSeekFilesError struct {
	*llm.LlmError
	// Detail is the parsed provider detail used only for error classification.
	Detail string
}

// Unwrap exposes the LlmError.
func (e *DeepSeekFilesError) Unwrap() error { return e.LlmError }

// NewDeepSeekFilesError builds the failure for one rejected Files response.
func NewDeepSeekFilesError(message string, status int, detail string, headers http.Header) *DeepSeekFilesError {
	code := "FILES_API"
	switch {
	case status == 401 || status == 403:
		code = "AUTH"
	case status == 429:
		code = "RATE_LIMIT"
	case status >= 500:
		code = "SERVER"
	}
	failure := llm.NewLlmError(message, code, &llm.LlmErrorOptions{Status: ptr(status), ProviderRetryAfterMs: RetryAfterMs(headers)})
	failure.HarnessError.Name = "DeepSeekFilesError"
	return &DeepSeekFilesError{LlmError: failure, Detail: detail}
}

var filesQuotaPattern = regexp.MustCompile(`(?i)(?:quota|storage|stored files|file count|too many files)`)

// IsFilesQuotaError reports whether an upload failure reports a provider
// storage or file-count quota.
func IsFilesQuotaError(err error) bool {
	var files *DeepSeekFilesError
	return errors.As(err, &files) && filesQuotaPattern.MatchString(files.Detail)
}

func invalidResponse(operation string) error {
	return llm.NewLlmError(fmt.Sprintf("DeepSeek Files API returned an invalid %s response.", operation), "INVALID_RESPONSE", nil)
}

// responseJSON decodes successful Files JSON with operation context.
func responseJSON(response *http.Response, operation string) (any, error) {
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return nil, llm.NewLlmError(fmt.Sprintf("DeepSeek Files API returned invalid JSON for %s (HTTP %d).", operation, response.StatusCode), "INVALID_RESPONSE",
			&llm.LlmErrorOptions{Status: ptr(response.StatusCode), Cause: err})
	}
	return value, nil
}

func parseFileObject(value any, operation string) (DeepSeekFileObject, error) {
	wire, ok := value.(map[string]any)
	if !ok {
		return DeepSeekFileObject{}, invalidResponse(operation)
	}
	createdAt := math.NaN()
	if text, ok := wire["created_at"].(string); ok {
		if parsed, ok := parseDate(text); ok {
			createdAt = math.Floor(float64(parsed.UnixMilli()) / 1_000)
		}
	}
	id, _ := wire["id"].(string)
	_, mimeOK := wire["mime_type"].(string)
	size, sizeOK := wire["size_bytes"].(float64)
	filename, _ := wire["filename"].(string)
	if id == "" || wire["type"] != "file" || !mimeOK || !sizeOK || !isSafeInteger(size) || size < 0 ||
		!isSafeInteger(createdAt) || createdAt < 0 || filename == "" {
		return DeepSeekFileObject{}, invalidResponse(operation)
	}
	return DeepSeekFileObject{ID: DeepSeekFileID(id), Bytes: size, CreatedAt: createdAt, Filename: filename}, nil
}

// parseDate approximates Date.parse for the ISO-8601 timestamps the Files API
// returns.
func parseDate(text string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02", time.RFC1123, time.RFC1123Z} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func filesErrorDetail(value any) (message *string, detail string) {
	envelope, _ := value.(map[string]any)
	fields, ok := envelope["error"].(map[string]any)
	if !ok {
		return nil, ""
	}
	if text, ok := fields["message"].(string); ok {
		message = &text
	}
	return message, ProviderErrorDetail(value)
}

// FilesClientOptions configure one DeepSeekFilesClient.
type FilesClientOptions struct {
	BaseURL string
	// Headers are the provider-resolved authentication headers for this endpoint.
	Headers map[string]string
	// HTTPClient is the test transport (nil = default, redirects refused).
	HTTPClient HTTPDoer
}

// DeepSeekFilesClient is the direct Files client retaining the configured URL
// root and refusing redirects before credentials can leave its origin.
type DeepSeekFilesClient struct {
	baseURL     string
	authHeaders map[string]string
	client      HTTPDoer
}

// NewDeepSeekFilesClient builds a client.
func NewDeepSeekFilesClient(options FilesClientOptions) *DeepSeekFilesClient {
	return &DeepSeekFilesClient{baseURL: MessagesAPIRoot(options.BaseURL), authHeaders: options.Headers, client: httpClient(options.HTTPClient)}
}

func (c *DeepSeekFilesClient) request(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err == nil {
		attribution, attributionErr := llm.AttributionHeaders(nil)
		if attributionErr != nil {
			return nil, attributionErr
		}
		for name, value := range attribution {
			request.Header.Set(name, value)
		}
		for name, value := range c.authHeaders {
			request.Header.Set(name, value)
		}
		request.Header.Set("anthropic-version", "2023-06-01")
		request.Header.Set("anthropic-beta", MessagesFilesBeta)
		if contentType != "" {
			request.Header.Set("content-type", contentType)
		}
	}
	var response *http.Response
	if err == nil {
		response, err = c.client.Do(request)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, llm.NewLlmError(fmt.Sprintf("DeepSeek Files API request to %s failed", c.baseURL), "TRANSPORT", &llm.LlmErrorOptions{Cause: err})
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}
	defer response.Body.Close()
	text, _ := io.ReadAll(response.Body)
	var parsed any
	_ = json.Unmarshal(text, &parsed)
	message, detail := filesErrorDetail(parsed)
	text2 := fmt.Sprintf("DeepSeek Files API error (HTTP %d)", response.StatusCode)
	if message != nil {
		text2 = *message
	}
	return nil, NewDeepSeekFilesError(text2, response.StatusCode, detail, response.Header)
}

// FileUpload is the input of one upload.
type FileUpload struct {
	Data                []byte
	MediaType           llm.ImageMediaType
	Filename            string
	ExpiresAfterSeconds float64
}

// Upload uploads one image with an explicit expiry. Messages omits expiry
// metadata; the returned deadline is upload creation plus the requested
// lifetime.
func (c *DeepSeekFilesClient) Upload(ctx context.Context, input FileUpload) (DeepSeekFileObject, error) {
	if len(input.Data) > MaxFileUploadBytes {
		return DeepSeekFileObject{}, llm.NewLlmError("DeepSeek Files API upload exceeds 128 MiB.", "INVALID_REQUEST", nil)
	}
	if !isSafeInteger(input.ExpiresAfterSeconds) || input.ExpiresAfterSeconds < MinFileExpirySeconds || input.ExpiresAfterSeconds > MaxFileExpirySeconds {
		return DeepSeekFileObject{}, llm.NewLlmError("DeepSeek file expiry must be between 3600 and 2592000 seconds.", "INVALID_REQUEST", nil)
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	_ = form.WriteField("expires_after[anchor]", "created_at")
	_ = form.WriteField("expires_after[seconds]", strconv.FormatFloat(input.ExpiresAfterSeconds, 'f', -1, 64))
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, escapeQuotes(input.Filename)))
	header.Set("Content-Type", string(input.MediaType))
	part, err := form.CreatePart(header)
	if err != nil {
		return DeepSeekFileObject{}, err
	}
	if _, err := part.Write(input.Data); err != nil {
		return DeepSeekFileObject{}, err
	}
	if err := form.Close(); err != nil {
		return DeepSeekFileObject{}, err
	}
	response, err := c.request(ctx, http.MethodPost, "/files", &body, form.FormDataContentType())
	if err != nil {
		return DeepSeekFileObject{}, err
	}
	value, err := responseJSON(response, "upload")
	if err != nil {
		return DeepSeekFileObject{}, err
	}
	file, err := parseFileObject(value, "upload")
	if err != nil {
		return DeepSeekFileObject{}, err
	}
	file.ExpiresAt = ptr(file.CreatedAt + input.ExpiresAfterSeconds)
	return file, nil
}

func escapeQuotes(text string) string {
	return strings.NewReplacer("\n", "%0A", "\r", "%0D", `"`, "%22").Replace(text)
}

// FileListOptions paginate `GET /files`.
type FileListOptions struct {
	After *DeepSeekFileID
	Limit *int
}

// List lists one provider-ordered page of files; null cursors are omitted.
func (c *DeepSeekFilesClient) List(ctx context.Context, options FileListOptions) (DeepSeekFilePage, error) {
	query := url.Values{}
	if options.After != nil {
		query.Set("after_id", string(*options.After))
	}
	if options.Limit != nil {
		query.Set("limit", strconv.Itoa(*options.Limit))
	}
	path := "/files?" + encodeSearchParams(query, options)
	response, err := c.request(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return DeepSeekFilePage{}, err
	}
	value, err := responseJSON(response, "list")
	if err != nil {
		return DeepSeekFilePage{}, err
	}
	wire, ok := value.(map[string]any)
	if !ok {
		return DeepSeekFilePage{}, invalidResponse("list")
	}
	data, dataOK := wire["data"].([]any)
	hasMore, moreOK := wire["has_more"].(bool)
	cursor := func(key string) (*DeepSeekFileID, bool) {
		raw := wire[key]
		if raw == nil {
			return nil, true
		}
		text, ok := raw.(string)
		if !ok {
			return nil, false
		}
		id := DeepSeekFileID(text)
		return &id, true
	}
	firstID, firstOK := cursor("first_id")
	lastID, lastOK := cursor("last_id")
	if !dataOK || !moreOK || !firstOK || !lastOK {
		return DeepSeekFilePage{}, invalidResponse("list")
	}
	page := DeepSeekFilePage{Data: make([]DeepSeekFileObject, 0, len(data)), FirstID: firstID, LastID: lastID, HasMore: hasMore}
	for _, item := range data {
		file, err := parseFileObject(item, "list")
		if err != nil {
			return DeepSeekFilePage{}, err
		}
		page.Data = append(page.Data, file)
	}
	return page, nil
}

// encodeSearchParams keeps URLSearchParams order (after_id, then limit).
func encodeSearchParams(query url.Values, options FileListOptions) string {
	parts := []string{}
	if options.After != nil {
		parts = append(parts, "after_id="+url.QueryEscape(query.Get("after_id")))
	}
	if options.Limit != nil {
		parts = append(parts, "limit="+url.QueryEscape(query.Get("limit")))
	}
	return strings.Join(parts, "&")
}

// Retrieve retrieves one file object.
func (c *DeepSeekFilesClient) Retrieve(ctx context.Context, fileID DeepSeekFileID) (DeepSeekFileObject, error) {
	response, err := c.request(ctx, http.MethodGet, "/files/"+encodeURIComponent(string(fileID)), nil, "")
	if err != nil {
		return DeepSeekFileObject{}, err
	}
	value, err := responseJSON(response, "retrieve")
	if err != nil {
		return DeepSeekFileObject{}, err
	}
	return parseFileObject(value, "retrieve")
}

// Delete deletes one provider file.
func (c *DeepSeekFilesClient) Delete(ctx context.Context, fileID DeepSeekFileID) error {
	response, err := c.request(ctx, http.MethodDelete, "/files/"+encodeURIComponent(string(fileID)), nil, "")
	if err != nil {
		return err
	}
	value, err := responseJSON(response, "delete")
	if err != nil {
		return err
	}
	wire, ok := value.(map[string]any)
	if !ok || wire["id"] != string(fileID) || wire["type"] != "file_deleted" {
		return invalidResponse("delete")
	}
	return nil
}

// encodeURIComponent is the JavaScript function of that name.
func encodeURIComponent(text string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if strings.IndexByte(unreserved, c) >= 0 {
			out.WriteByte(c)
		} else {
			fmt.Fprintf(&out, "%%%02X", c)
		}
	}
	return out.String()
}
