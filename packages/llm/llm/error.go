// Port of DSH packages/llm/llm/src/error.ts.
//
// LLM failure codes and helpers over the shared Harness error base
// (packages/util/error, re-exported here as HarnessError).

package llm

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// HarnessError is the shared Harness error base (DSH re-export).
type HarnessError = dsherror.HarnessError

// llmFailureCode is one entry of LLM_FAILURE_CODES.
type llmFailureCode struct {
	Code        string
	RetryChoice bool
}

// llmFailureCodes is DSH LLM_FAILURE_CODES in definition order.
var llmFailureCodes = []llmFailureCode{
	{"ABORTED", false}, {"ACCOUNT_QUOTA", false}, {"ACCOUNT_SIGN_IN_REQUIRED", false}, {"ACCOUNT_TOKEN_INVALID", false},
	{"AUTH", false}, {"CLIENT_UPGRADE_REQUIRED", false}, {"CONTENT_REFUSED", false}, {"CONTEXT_WINDOW_EXCEEDED", false},
	{"DISCOVERY_FAILED", false}, {"DISCOVERY_UNSUPPORTED", false}, {"DUPLICATE_ADAPTER", false}, {"DUPLICATE_DIRECTORY", false},
	{"DUPLICATE_DISCOVERY", false}, {"EMPTY_RESPONSE", true}, {"FILES_API", false}, {"IMAGE_OFFLOAD_REQUIRED", false},
	{"INVALID_ADAPTER", false}, {"INVALID_CATALOG", false}, {"INVALID_CONFIG", false}, {"INVALID_CREDENTIAL", false},
	{"INVALID_DIRECTORY", false}, {"INVALID_DISCOVERY", false}, {"INVALID_MODEL_CONTEXT", false}, {"INVALID_MODEL_INFO", false},
	{"INVALID_MODEL_MAX_TOKENS", false}, {"INVALID_MODEL_REASONING", false}, {"INVALID_PREPARED_CALL", false},
	{"INVALID_REPLAY_STATE", false}, {"INVALID_REQUEST", false}, {"INVALID_RESPONSE", false},
	// Completed tool-call arguments are invalid JSON or not an object.
	{"INVALID_TOOL_ARGUMENTS", true},
	{"MALFORMED_RESPONSE", true}, {"MISSING_CREDENTIAL", false}, {"MODEL_SWITCH_COMPACTION_FAILED", false},
	{"MODEL_UNSUPPORTED", false}, {"NO_ADAPTER", false}, {"NO_CREDENTIAL_STORE", false}, {"NO_DISCOVERY", false},
	{"PI_AI_ERROR", false}, {"QUOTA", true}, {"RATE_LIMIT", true}, {"REGISTRATION_DISPOSED", false},
	{"REQUEST_EXTENSION", false}, {"REQUEST_HEADERS", false}, {"SERVER", true}, {"STREAM_CLOSED", true},
	{"TIMEOUT", true}, {"TRANSPORT", true}, {"UNKNOWN", false}, {"UNKNOWN_MODEL", false},
	{"UNSTORABLE_PROVIDER_ID", false}, {"UNSUPPORTED_CONTENT", false}, {"UNSUPPORTED_OPTION", false},
	{"UNSUPPORTED_REASONING_EFFORT", false},
}

// LlmFailureCodes returns every built-in failure code, in definition order
// (DSH `Object.keys(LLM_FAILURE_CODES)`).
func LlmFailureCodes() []string {
	out := make([]string, len(llmFailureCodes))
	for i, entry := range llmFailureCodes {
		out[i] = entry.Code
	}
	return out
}

// IsBuiltinLlmFailureCode reports whether code is a built-in code or an
// unclassified `HTTP_<n>` status code (DSH `BuiltinLlmFailureCode`).
func IsBuiltinLlmFailureCode(code string) bool {
	for _, entry := range llmFailureCodes {
		if entry.Code == code {
			return true
		}
	}
	return httpCode.MatchString(code)
}

var httpCode = regexp.MustCompile(`^HTTP_-?\d+(\.\d+)?$`)

// RetryCodeChoices are the codes offered as retry-policy choices, in
// definition order (DSH RETRY_CODE_CHOICES).
var RetryCodeChoices = func() []string {
	out := []string{}
	for _, entry := range llmFailureCodes {
		if entry.RetryChoice {
			out = append(out, entry.Code)
		}
	}
	return out
}()

// Canonical provider-neutral codes.
const (
	ContextWindowExceededCode = "CONTEXT_WINDOW_EXCEEDED"
	QuotaExceededCode         = "QUOTA"
	AccountQuotaExceededCode  = "ACCOUNT_QUOTA"
	EmptyResponseCode         = "EMPTY_RESPONSE"
	InvalidCredentialCode     = "INVALID_CREDENTIAL"
	ImageOffloadRequiredCode  = "IMAGE_OFFLOAD_REQUIRED"
)

var (
	structuredContextOverflow = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])context[\s_-](?:length|window)[\s_-]` +
		`(?:exceed(?:ed|s)?|overflow(?:ed)?|limit[\s_-]exceeded)(?:$|[^a-z0-9])`)
	maximumContext     = regexp.MustCompile(`(?i)\b(?:maximum|max)(?:\s+(?:allowed|supported))?\s+context\s+(?:length|window)\b`)
	tooLargeForContext = regexp.MustCompile(`(?i)\b(?:request|prompt|input|messages?)\s+(?:is\s+|are\s+)?` +
		`too\s+(?:large|long)\s+for\s+(?:(?:this|the)\s+)?` +
		`(?:model(?:'s)?\s+)?context(?:\s+window)?\b`)
	tooLongForModel     = regexp.MustCompile(`(?i)\b(?:input|prompt|request)\s+(?:is\s+)?too\s+(?:long|large)\s+for\s+(?:this|the)\s+model\b`)
	exceedsModelContext = regexp.MustCompile(`(?i)\b(?:input|prompt|request|messages?)\b.{0,40}` +
		`\b(?:exceed(?:s|ed)?|overflows?|is\s+larger\s+than)\b.{0,40}` +
		`\b(?:the\s+)?(?:model(?:'s)?\s+)?context(?:\s+(?:length|window))?\b`)
	quotaPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\binsufficient[\s_-]+(?:quota|balance|credits?)\b`),
		regexp.MustCompile(`(?i)\b(?:quota|usage[\s_-]+limit)[\s_-]+(?:exceeded|exhausted|reached)\b`),
		regexp.MustCompile(`(?i)\bexceed(?:ed|s)?[\s_-]+(?:(?:your|the)[\s_-]+)?(?:current[\s_-]+)?quota\b`),
		regexp.MustCompile(`(?i)\b(?:balance|credits?)[\s_-]+(?:exhausted|depleted)\b`),
		regexp.MustCompile(`(?i)\bout[\s_-]+of[\s_-]+(?:credits?|budget)\b`),
	}
)

// IsContextWindowExceededError recognizes context-overflow wording used by
// OpenAI-compatible providers and library adapters.
func IsContextWindowExceededError(detail string) bool {
	return structuredContextOverflow.MatchString(detail) || maximumContext.MatchString(detail) ||
		tooLargeForContext.MatchString(detail) || tooLongForModel.MatchString(detail) ||
		exceedsModelContext.MatchString(detail)
}

// IsQuotaExceededError recognizes terminal quota, balance, credit, budget,
// or usage-limit wording (not a transient rate limit).
func IsQuotaExceededError(detail string) bool {
	for _, pattern := range quotaPatterns {
		if pattern.MatchString(detail) {
			return true
		}
	}
	return false
}

// ErrorChain renders a value with its full cause chain and multi-error
// members, for diagnostics only (never parse the result; route on codes).
// The outermost message comes first and each cause is appended with ": ";
// a cause already contained at the end of its wrapper's message (Go's
// fmt.Errorf("…: %w") convention, DSH's verbatim repeat) is not repeated.
// Members of an error with `Unwrap() []error` are bracketed and "; "-joined.
func ErrorChain(value any) string {
	path := map[any]bool{}
	var render func(current any) string
	render = func(current any) (out string) {
		key, keyed := identity(current)
		if keyed {
			if path[key] {
				return "<circular cause>"
			}
			path[key] = true
			defer delete(path, key)
		}
		defer func() {
			if recover() != nil {
				out = "<unrenderable value>"
			}
		}()
		err, isError := current.(error)
		if !isError {
			if current == nil {
				return "undefined"
			}
			return fmt.Sprint(current)
		}
		message := err.Error()
		if message == "" {
			message = errorName(err)
		}
		members := ""
		var cause error
		switch unwrapper := err.(type) {
		case interface{ Unwrap() []error }:
			list := unwrapper.Unwrap()
			if len(list) > 0 {
				rendered := make([]string, len(list))
				for i, member := range list {
					rendered[i] = render(member)
				}
				members = " [" + strings.Join(rendered, "; ") + "]"
				// errors.Join renders its members as its own message.
				if message == joinedMessage(list) {
					message = errorName(err)
				}
			}
		case interface{ Unwrap() error }:
			cause = unwrapper.Unwrap()
		}
		causeText := ""
		if cause != nil {
			causeText = render(cause)
		}
		if causeText == "" || causeText == message || strings.HasSuffix(message, causeText) {
			return message + members
		}
		return message + members + ": " + causeText
	}
	return render(value)
}

func joinedMessage(list []error) string {
	parts := make([]string, 0, len(list))
	for _, err := range list {
		if err != nil {
			parts = append(parts, err.Error())
		}
	}
	return strings.Join(parts, "\n")
}

func identity(value any) (any, bool) {
	if value == nil {
		return nil, false
	}
	typ := reflect.TypeOf(value)
	if !typ.Comparable() {
		return nil, false
	}
	return value, true
}

// errorName is the JS `error.name` analogue: ErrorName() when the error
// reports one, otherwise its Go type name.
func errorName(err error) string {
	if named, ok := err.(interface{ ErrorName() string }); ok {
		return named.ErrorName()
	}
	if err == nil {
		return "Error"
	}
	name := reflect.TypeOf(err).String()
	return strings.TrimPrefix(name, "*")
}

// IsHarnessError reports whether value itself (not its cause chain) is a
// Harness error: a *HarnessError or a type embedding one.
func IsHarnessError(value any) bool {
	_, ok := value.(dsherror.Coded)
	return ok
}
