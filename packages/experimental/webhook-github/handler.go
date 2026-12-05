// Port of DSH packages/experimental/webhook-github/src/handler.ts.
//
// GitHub HTTP authentication, parsing, and fire-and-forget dispatch.

package webhookgithub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/credentials/credentials"
	"github.com/zeokeel/zeokeel/packages/experimental/webhook"
	"github.com/zeokeel/zeokeel/packages/host/webserver"
	"github.com/zeokeel/zeokeel/packages/util/values"
)

// GitHubWebhookHandlerConfig holds the handler values validated once at plugin
// load.
type GitHubWebhookHandlerConfig struct {
	Source       string
	SecretEnv    credentials.CredentialRef
	MaxBodyBytes int
}

// Handler is the exact-route handler shape (`WebRoute['handler']`).
type Handler = webserver.WebHandler

// signaturePattern is `^sha256=[0-9a-fA-F]{64}$` — GitHub's documented header
// shape for a SHA-256 HMAC digest.
var signaturePattern = regexp.MustCompile(`^sha256=([0-9a-fA-F]{64})$`)

// requiredHeader requires one unambiguous non-empty request header.
func requiredHeader(request *http.Request, name string) (string, *HTTPError) {
	values := request.Header.Values(name)
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		return "", newHTTPError(400, "missing "+strings.ToLower(name)+" header")
	}
	return values[0], nil
}

// isJSONContentType reports whether the Content-Type names JSON with at most
// one UTF-8 charset parameter.
func isJSONContentType(value string) bool {
	if value == "" {
		return false
	}
	parts := strings.Split(value, ";")
	for index := range parts {
		parts[index] = strings.TrimSpace(parts[index])
	}
	if len(parts) == 0 || !strings.EqualFold(parts[0], "application/json") {
		return false
	}
	if len(parts) == 1 {
		return true
	}
	if len(parts) != 2 {
		return false
	}
	parameter := parts[1]
	return strings.EqualFold(parameter, "charset=utf-8") || strings.EqualFold(parameter, `charset="utf-8"`)
}

// respond sends one empty or plain-text response exactly once.
func respond(response http.ResponseWriter, status int, message string) {
	if message == "" {
		response.WriteHeader(status)
		return
	}
	response.Header().Set("content-type", "text/plain; charset=utf-8")
	response.WriteHeader(status)
	_, _ = response.Write([]byte(message))
}

// parsePayload converts a parsed body into the adapter's signed-object
// guarantee.
func parsePayload(body string) (GitHubJSONObject, *HTTPError) {
	var parsed any
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		// JSON parsing is the only operation here; no other failure is
		// normalized.
		return nil, newHTTPError(400, "request body is not valid JSON")
	}
	object, ok := parsed.(map[string]any)
	if !ok || object == nil {
		return nil, newHTTPError(400, "GitHub webhook payload must be a JSON object")
	}
	snapshot, lossless := values.SnapshotJsonValue(object)
	if !lossless {
		return nil, newHTTPError(400, "GitHub webhook payload is not lossless JSON")
	}
	return snapshot.(map[string]any), nil
}

// verifySignature reports whether signature is the SHA-256 HMAC of body under
// secret, in constant time. GitHub documents the header as
// `sha256=<hex digest>`; a missing prefix, wrong length, or non-hex digest is
// refused without comparing.
func verifySignature(secret string, body []byte, signature string) bool {
	match := signaturePattern.FindStringSubmatch(strings.TrimSpace(signature))
	if match == nil {
		return false
	}
	provided, err := hex.DecodeString(match[1])
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(mac.Sum(nil), provided)
}

// CreateGitHubWebhookHandler creates one exact-route GitHub handler. It answers
// after in-memory dispatch, never rule settlement.
func CreateGitHubWebhookHandler(ctx cordis.Context, config GitHubWebhookHandlerConfig) Handler {
	return func(response http.ResponseWriter, request *http.Request, _ webserver.PeerScope) error {
		if refusal := handleGitHubWebhook(ctx, config, response, request); refusal != nil {
			respond(response, refusal.Status, refusal.Message)
			return nil
		}
		respond(response, 202, "")
		return nil
	}
}

// declaredContentLength is the raw Content-Length header. Go's server moves the
// length into request.ContentLength and strips the header, so the parsed value is
// rendered back into the decimal shape readBoundedUtf8Body validates.
func declaredContentLength(request *http.Request) string {
	if header := request.Header.Get("Content-Length"); header != "" {
		return header
	}
	if request.ContentLength >= 0 {
		return strconv.FormatInt(request.ContentLength, 10)
	}
	// -1: no declared length (chunked transfer).
	return ""
}

// nowMillis is the host receipt clock (DSH `Date.now()`).
var nowMillis = func() int64 { return time.Now().UnixMilli() }

// handleGitHubWebhook runs one request; nil means "accepted, answer 202".
func handleGitHubWebhook(
	ctx cordis.Context,
	config GitHubWebhookHandlerConfig,
	response http.ResponseWriter,
	request *http.Request,
) *HTTPError {
	if request.Method != http.MethodPost {
		response.Header().Set("allow", "POST")
		return newHTTPError(405, "method not allowed")
	}
	if !isJSONContentType(request.Header.Get("Content-Type")) {
		return newHTTPError(415, "content type must be application/json")
	}
	body, bodyErr := ReadBoundedUTF8Body(request.Body, declaredContentLength(request), config.MaxBodyBytes)
	if bodyErr != nil {
		return bodyErr
	}
	signature, headerErr := requiredHeader(request, HeaderSignature)
	if headerErr != nil {
		return headerErr
	}
	deliveryID, headerErr := requiredHeader(request, HeaderDelivery)
	if headerErr != nil {
		return headerErr
	}
	eventName, headerErr := requiredHeader(request, HeaderEvent)
	if headerErr != nil {
		return headerErr
	}
	secret, configured, credentialErr := credentials.ResolveCredentialRef(ctx, config.SecretEnv)
	if credentialErr != nil {
		ctx.Logger().Warn("webhook-github: request failed", nil)
		return newHTTPError(503, "webhook ingress is unavailable")
	}
	if !configured || secret == "" {
		return newHTTPError(503, "GitHub webhook secret is unavailable")
	}
	if !verifySignature(secret, []byte(body), signature) {
		// Verification details carry no response information safe or useful to
		// the sender.
		return newHTTPError(401, "invalid webhook signature")
	}
	payload, payloadErr := parsePayload(body)
	if payloadErr != nil {
		return payloadErr
	}
	delivery := webhook.VerifiedWebhookDelivery{
		Kind:       "github",
		Source:     webhook.NewWebhookSourceID(config.Source),
		DeliveryID: webhook.NewWebhookDeliveryID(deliveryID),
		Event:      GitHubEventValue(GitHubWebhookEvent{Name: eventName, Payload: payload}),
		ReceivedAt: float64(nowMillis()),
	}
	runtime, runtimeErr := ctx.Require(webhook.Key)
	if runtimeErr != nil {
		ctx.Logger().Warn("webhook-github: dispatch unavailable", nil)
		return newHTTPError(503, "webhook runtime is unavailable")
	}
	if dispatchErr := runtime.Dispatch(delivery); dispatchErr != nil {
		ctx.Logger().Warn("webhook-github: dispatch unavailable", nil)
		return newHTTPError(503, "webhook runtime is unavailable")
	}
	return nil
}
