// Port of DSH packages/experimental/forge-gitlab/src/api.ts.
//
// GitLab REST and GraphQL reads and writes through `glab api`, with failures
// mapped to forge codes.

package forgegitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// APIFailure is the mapped failure of a read, or nil.
type APIFailure = *forge.ForgeFailure

// APIResult is a parsed JSON answer, or why GitLab did not give one. Err is
// set only for an abort (the caller's cause) or a runner failure DSH rethrows.
type APIResult struct {
	OK      bool
	Body    any
	Failure *forge.ForgeFailure
	Err     error
}

// PageResult is a parsed REST page with GitLab's `X-Total` count, which is nil
// when GitLab omits it.
type PageResult struct {
	OK      bool
	Body    any
	Total   *int
	Failure *forge.ForgeFailure
	Err     error
}

// WriteResult is the answer to a write: its parsed body once GitLab accepted
// it, else the HTTP status GitLab answered with (if any), the body it answered
// with, and the failure.
type WriteResult struct {
	OK      bool
	Body    any
	Status  *int
	Failure *forge.ForgeActionFailure
	Err     error
}

// MutationResult is a GraphQL mutation's payload once GitLab applied it, or the
// failure.
type MutationResult struct {
	OK      bool
	Payload map[string]any
	Failure *forge.ForgeActionFailure
	Err     error
}

// httpStatusPattern is the status code `glab api` appends to the message of a
// failed request.
var httpStatusPattern = regexp.MustCompile(`\(HTTP ([0-9]{3})\)`)

// authenticationPattern matches what `glab` prints for a host it has no
// credentials for, or GitLab for rejected credentials.
var authenticationPattern = regexp.MustCompile(`(?i)\bUnauthenticated\b|glab auth login|401 Unauthorized|\(HTTP 401\)|invalid_token`)

// QueryLimitPattern matches GraphQL refusals of a query over GitLab's
// complexity or size limits, which a smaller query avoids.
var QueryLimitPattern = regexp.MustCompile(`exceeds max complexity|Query too large|exceeds max depth`)

// lastLinePattern strips `glab:` and `ERROR` decorations from a diagnostic
// line.
var lastLinePattern = regexp.MustCompile(`^\s*(?:glab:|ERROR)\s*`)

// GitLabApi reads and writes one GitLab host through a `glab` runner. Every
// request names its host, so `glab` never infers one from a checkout or the
// environment.
type GitLabApi struct {
	glab GlabRunner
}

// NewGitLabApi builds the reads and writes of one `glab` runner.
func NewGitLabApi(glab GlabRunner) *GitLabApi { return &GitLabApi{glab: glab} }

// Rest reads a REST resource as JSON. path is the API path below `/api/v4/`,
// with its query.
func (a *GitLabApi) Rest(ctx context.Context, host, path string) APIResult {
	output, failure, err := a.attempt(ctx, []string{"api", "--hostname", host, path}, nil)
	if err != nil {
		return APIResult{Err: err}
	}
	if failure != nil {
		return APIResult{Failure: failure}
	}
	return parsedOutput(output)
}

// RestPage reads one page of a REST list with GitLab's `X-Total` count of all
// its entries.
func (a *GitLabApi) RestPage(ctx context.Context, host, path string) PageResult {
	output, failure, err := a.attempt(ctx, []string{"api", "-i", "--hostname", host, path}, nil)
	if err != nil {
		return PageResult{Err: err}
	}
	if failure != nil {
		return PageResult{Failure: failure}
	}
	if output.ExitCode != 0 {
		failed := FailureOf(output)
		return PageResult{Failure: &failed}
	}
	headers, body := splitPageOutput(output.Stdout)
	var total *int
	if match := xTotalPattern.FindStringSubmatch(headers); match != nil {
		converted, err := strconv.Atoi(match[1])
		if err == nil {
			total = &converted
		}
	}
	page := parsedOutput(GlabOutput{ExitCode: output.ExitCode, Stdout: body})
	if !page.OK {
		return PageResult{Failure: page.Failure}
	}
	return PageResult{OK: true, Body: page.Body, Total: total}
}

// splitPageOutput separates the response headers from the body at the first
// blank line (`/\r?\n\r?\n/`).
func splitPageOutput(stdout string) (string, string) {
	best := -1
	bestLength := 0
	for _, separator := range []string{"\n\n", "\n\r\n", "\r\n\n", "\r\n\r\n"} {
		index := strings.Index(stdout, separator)
		if index < 0 {
			continue
		}
		if best < 0 || index < best {
			best, bestLength = index, len(separator)
		}
	}
	if best < 0 {
		return "", stdout
	}
	return stdout[:best], stdout[best+bestLength:]
}

// xTotalPattern matches GitLab's total count header.
var xTotalPattern = regexp.MustCompile(`(?im)^x-total:[ \t]*([0-9]+)[ \t\r]*$`)

// RestText reads a REST resource as text, such as a raw file. The failure is
// nil when GitLab answered.
func (a *GitLabApi) RestText(ctx context.Context, host, path string) (string, *forge.ForgeFailure, error) {
	output, failure, err := a.attempt(ctx, []string{"api", "--hostname", host, path}, nil)
	if err != nil {
		return "", nil, err
	}
	if failure != nil {
		return "", failure, nil
	}
	if output.ExitCode != 0 {
		failed := FailureOf(output)
		return "", &failed, nil
	}
	return output.Stdout, nil, nil
}

// Graphql runs a GraphQL query whose document and variables travel as JSON on
// stdin.
func (a *GitLabApi) Graphql(ctx context.Context, host, query string, variables map[string]any) APIResult {
	input := graphqlInput(query, variables)
	output, failure, err := a.attempt(ctx, []string{"api", "graphql", "--hostname", host, "--input", "-", "-H", "Content-Type: application/json"}, &input)
	if err != nil {
		return APIResult{Err: err}
	}
	if failure != nil {
		return APIResult{Failure: failure}
	}
	body, _ := jsParseJSON(output.Stdout)
	if messages := graphqlErrors(body); len(messages) > 0 {
		message := strings.Join(messages, "; ")
		code := forge.FailureUnavailable
		if QueryLimitPattern.MatchString(message) {
			code = forge.FailureTooLarge
		} else if authenticationPattern.MatchString(message) {
			code = forge.FailureUnauthenticated
		}
		return APIResult{Failure: &forge.ForgeFailure{Code: code, Message: message}}
	}
	if output.ExitCode != 0 {
		failed := FailureOf(output)
		return APIResult{Failure: &failed}
	}
	if record, ok := asObject(body); ok {
		if data, present := record["data"]; present {
			if dataRecord, isObject := asObject(data); isObject && data != nil {
				return APIResult{OK: true, Body: map[string]any(dataRecord)}
			}
		}
	}
	return APIResult{Failure: &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "GitLab returned no GraphQL data"}}
}

// Write sends one REST or GraphQL write once, without retrying.
func (a *GitLabApi) Write(ctx context.Context, host string, args []string, input *string) WriteResult {
	output, err := a.glab(ctx, append([]string{"api", "--hostname", host}, args...), input)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return WriteResult{Err: cause}
		}
		var timeout *GlabTimeoutError
		var limit *GlabOutputLimitError
		var unavailable *GlabUnavailableError
		switch {
		case errors.As(err, &timeout):
			// A write that outlived its deadline may have been applied.
			return WriteResult{Failure: &forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: timeout.Message}}
		case errors.As(err, &limit):
			return WriteResult{Failure: &forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: limit.Message}}
		case errors.As(err, &unavailable):
			return WriteResult{Failure: &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: unavailable.Message}}
		}
		return WriteResult{Err: err}
	}
	body, _ := jsParseJSON(output.Stdout)
	if output.ExitCode == 0 {
		return WriteResult{OK: true, Body: body}
	}
	failed := FailureOf(output)
	var status *int
	if match := httpStatusPattern.FindStringSubmatch(output.Stderr); match != nil {
		if converted, err := strconv.Atoi(match[1]); err == nil {
			status = &converted
		}
	}
	code := forge.ActionUnknown
	switch {
	case status != nil && *status == 401:
		code = forge.ActionUnauthenticated
	case status == nil && authenticationPattern.MatchString(output.Stderr):
		code = forge.ActionUnauthenticated
	case status != nil && *status < 500:
		code = forge.ActionFailed
	}
	return WriteResult{Status: status, Body: body, Failure: &forge.ForgeActionFailure{Code: code, Message: failed.Message}}
}

// Mutate runs one GraphQL mutation once, with its document and variables as
// JSON on stdin. field is the mutation field whose payload holds the mutation's
// `errors`.
func (a *GitLabApi) Mutate(ctx context.Context, host, query string, variables map[string]any, field string) MutationResult {
	input := graphqlInput(query, variables)
	written := a.Write(ctx, host, []string{"graphql", "--input", "-", "-H", "Content-Type: application/json"}, &input)
	if written.Err != nil {
		return MutationResult{Err: written.Err}
	}
	answer, _ := asObject(written.Body)
	var answerData object
	if answer != nil {
		if data, present := answer["data"]; present {
			answerData, _ = asObject(data)
		}
	}
	var payload map[string]any
	if answerData != nil {
		payload, _ = asObject(answerData[field])
	}
	if payload != nil {
		if errorsValue, present := payload["errors"]; present && errorsValue != nil {
			if list, ok := errorsValue.([]any); ok {
				messages := make([]string, 0, len(list))
				valid := true
				for _, entry := range list {
					text, ok := entry.(string)
					if !ok {
						valid = false
						break
					}
					messages = append(messages, text)
				}
				if valid && len(messages) > 0 {
					return MutationResult{Failure: &forge.ForgeActionFailure{Code: forge.ActionFailed, Message: strings.Join(messages, "; ")}}
				}
			}
		}
		if written.OK {
			return MutationResult{OK: true, Payload: payload}
		}
	}
	var messages []string
	if answer != nil {
		if errorsValue, present := answer["errors"]; present && errorsValue != nil {
			if list, ok := errorsValue.([]any); ok {
				for _, entry := range list {
					if record, ok := asObject(entry); ok {
						if message, ok := record.requiredString("message"); ok {
							messages = append(messages, message)
						}
					}
				}
			}
		}
	}
	if len(messages) > 0 {
		message := strings.Join(messages, "; ")
		code := forge.ActionFailed
		if authenticationPattern.MatchString(message) {
			code = forge.ActionUnauthenticated
		}
		return MutationResult{Failure: &forge.ForgeActionFailure{Code: code, Message: message}}
	}
	if written.OK {
		return MutationResult{Failure: &forge.ForgeActionFailure{Code: forge.ActionUnknown, Message: "unexpected GitLab response to " + field}}
	}
	return MutationResult{Failure: written.Failure}
}

// attempt runs `glab`, mapping a runner that cannot finish to a failure. A
// non-nil error is a rethrow of the abort reason or of an unexpected runner
// failure.
func (a *GitLabApi) attempt(ctx context.Context, args []string, input *string) (GlabOutput, *forge.ForgeFailure, error) {
	output, err := a.glab(ctx, args, input)
	if err == nil {
		return output, nil, nil
	}
	if cause := context.Cause(ctx); cause != nil {
		return GlabOutput{}, nil, cause
	}
	var limit *GlabOutputLimitError
	var unavailable *GlabUnavailableError
	var timeout *GlabTimeoutError
	switch {
	case errors.As(err, &limit):
		return GlabOutput{}, &forge.ForgeFailure{Code: forge.FailureTooLarge, Message: limit.Message}, nil
	case errors.As(err, &unavailable):
		return GlabOutput{}, &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: unavailable.Message}, nil
	case errors.As(err, &timeout):
		return GlabOutput{}, &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: timeout.Message}, nil
	}
	return GlabOutput{}, nil, err
}

// graphqlInput is the JSON body of one GraphQL request.
func graphqlInput(query string, variables map[string]any) string {
	if variables == nil {
		variables = map[string]any{}
	}
	return `{"query":` + jsQuote(query) + `,"variables":` + jsonCompact(variables) + `}`
}

// jsonCompact serializes a value as `JSON.stringify` does, without HTML
// escaping.
func jsonCompact(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buffer.String(), "\n")
}

// parsedOutput parses the output of a request that may have failed.
func parsedOutput(output GlabOutput) APIResult {
	if output.ExitCode != 0 {
		failed := FailureOf(output)
		return APIResult{Failure: &failed}
	}
	body, ok := jsParseJSON(output.Stdout)
	if !ok {
		return APIResult{Failure: &forge.ForgeFailure{Code: forge.FailureUnavailable, Message: "GitLab returned output that is not JSON"}}
	}
	return APIResult{OK: true, Body: body}
}

// FailureOf maps a failed `glab api` run to a forge failure: HTTP 404 is
// `not-found`, a diagnostic about credentials or HTTP 401 is `unauthenticated`,
// HTTP 406 and 413 are `too-large`, and anything else is `unavailable` with
// GitLab's message.
func FailureOf(output GlabOutput) forge.ForgeFailure {
	message, ok := lastLine(output.Stderr)
	if !ok {
		message, ok = lastLine(output.Stdout)
	}
	if !ok {
		message = "glab exited with status " + strconv.Itoa(output.ExitCode)
	}
	status := ""
	if match := httpStatusPattern.FindStringSubmatch(output.Stderr); match != nil {
		status = match[1]
	}
	switch {
	case status == "404":
		return forge.ForgeFailure{Code: forge.FailureNotFound, Message: message}
	case authenticationPattern.MatchString(output.Stderr) || status == "401":
		return forge.ForgeFailure{Code: forge.FailureUnauthenticated, Message: message}
	case status == "406" || status == "413":
		return forge.ForgeFailure{Code: forge.FailureTooLarge, Message: message}
	}
	return forge.ForgeFailure{Code: forge.FailureUnavailable, Message: message}
}

// graphqlErrors is the messages of a GraphQL answer's `errors`, empty when it
// has none.
func graphqlErrors(body any) []string {
	record, ok := asObject(body)
	if !ok {
		return nil
	}
	value, present := record["errors"]
	if !present {
		return nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	messages := make([]string, 0, len(list))
	for _, entry := range list {
		message := "GitLab reported a GraphQL error"
		if record, ok := asObject(entry); ok {
			if text, ok := record.requiredString("message"); ok {
				message = text
			}
		}
		messages = append(messages, message)
	}
	return messages
}

// lastLine is the last non-empty line of a stream, without the `glab:` prefix
// and decoration.
func lastLine(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	last := ""
	found := false
	for _, line := range lines {
		cleaned := strings.TrimSpace(lastLinePattern.ReplaceAllString(line, ""))
		if cleaned != "" {
			last = cleaned
			found = true
		}
	}
	return last, found
}
