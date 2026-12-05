// Port of DSH packages/experimental/forge-github/src/mutation.ts.
//
// GitHub GraphQL mutations sent once through `gh`, with the document and
// variables as JSON on standard input.

package forgegithub

import (
	"context"
	"regexp"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// refusedStatus matches HTTP statuses that mean GitHub refused the request, so
// it changed nothing, as `gh api` names them in its diagnostic.
var refusedStatus = regexp.MustCompile(`\(HTTP (?:400|401|403|404|409|422)\)`)

// mutationRefusals are GraphQL error types that mean GitHub refused a mutation
// before applying it.
var mutationRefusals = map[string]bool{
	"FORBIDDEN": true, "INSUFFICIENT_SCOPES": true, "NOT_FOUND": true, "RATE_LIMITED": true, "UNPROCESSABLE": true,
}

// GraphqlMutation is one mutation and the payload field that holds its result.
type GraphqlMutation struct {
	// Query is the GraphQL document with one mutation field.
	Query string
	// Field is the name of the mutation field.
	Field string
	// Variables are the document's variables.
	Variables any
}

// MutationResult is a mutation's result: the payload once GitHub applied it,
// `failed` when GitHub refused it, or `unknown` when the mutation may have been
// applied.
type MutationResult struct {
	OK      bool
	Payload any
	Code    string
	Message string
}

// GraphqlWriter runs one mutation on host through SendMutation.
type GraphqlWriter func(ctx context.Context, host string, mutation GraphqlMutation) (*forge.ForgeActionFailure, error)

// SendMutation sends one mutation with its query and variables as JSON on
// stdin. The mutation is never retried.
func SendMutation(gh GhRunner, host string, mutation GraphqlMutation, signal context.Context) (MutationResult, error) {
	type body struct {
		Query     string `json:"query"`
		Variables any    `json:"variables"`
	}
	input := marshalJSON(body{Query: mutation.Query, Variables: mutation.Variables})
	output, err := gh(signal, []string{"api", "graphql", "--hostname", host, "--input", "-"}, &input)
	if err != nil {
		code := "unknown"
		var unavailable *GhUnavailableError
		if asUnavailable(err, &unavailable) {
			code = "failed"
		}
		return MutationResult{Code: code, Message: err.Error()}, nil
	}
	parsed, _ := parseJSON(output.Stdout)
	payload := map[string]any(nil)
	if object, ok := asObject(parsed); ok {
		if data, ok := asObject(object["data"]); ok {
			payload = data
		}
	}
	if payload != nil {
		if value, exists := payload[mutation.Field]; exists && value != nil {
			return MutationResult{OK: true, Payload: value}, nil
		}
	}
	if errors, ok := graphqlErrorsOf(parsed); ok {
		refused := true
		messages := make([]string, 0, len(errors))
		for _, entry := range errors {
			if entry.Type == nil || !mutationRefusals[*entry.Type] {
				refused = false
			}
			messages = append(messages, entry.Message)
		}
		code := "unknown"
		if refused {
			code = "failed"
		}
		return MutationResult{Code: code, Message: strings.Join(messages, "; ")}, nil
	}
	if output.ExitCode != 0 {
		message := strings.TrimSpace(output.Stderr)
		if message == "" {
			message = strings.TrimSpace(output.Stdout)
		}
		if message == "" {
			message = "gh exited with " + itoa(output.ExitCode)
		}
		code := "unknown"
		if refusedStatus.MatchString(output.Stderr) {
			code = "failed"
		}
		return MutationResult{Code: code, Message: message}, nil
	}
	return MutationResult{Code: "unknown", Message: "unexpected GitHub response to " + mutation.Field}, nil
}

// graphqlErrorsOf validates `{ errors: [{ message, type? }] }` with at least
// one entry.
func graphqlErrorsOf(body any) ([]graphqlError, bool) {
	object, ok := asObject(body)
	if !ok {
		return nil, false
	}
	raw, exists := object["errors"]
	if !exists || raw == nil {
		return nil, false
	}
	entries, ok := asArray(raw)
	if !ok || len(entries) == 0 {
		return nil, false
	}
	errors := make([]graphqlError, 0, len(entries))
	for _, item := range entries {
		entry, ok := asObject(item)
		if !ok {
			return nil, false
		}
		message, ok := asString(entry["message"])
		if !ok {
			return nil, false
		}
		parsed := graphqlError{Message: message}
		if rawType, exists := entry["type"]; exists && rawType != nil {
			value, ok := asString(rawType)
			if !ok {
				return nil, false
			}
			parsed.Type = &value
		}
		errors = append(errors, parsed)
	}
	return errors, true
}

// asUnavailable reports whether err is a GhUnavailableError.
func asUnavailable(err error, target **GhUnavailableError) bool {
	for err != nil {
		if typed, ok := err.(*GhUnavailableError); ok {
			*target = typed
			return true
		}
		type unwrapper interface{ Unwrap() error }
		wrapped, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = wrapped.Unwrap()
	}
	return false
}
