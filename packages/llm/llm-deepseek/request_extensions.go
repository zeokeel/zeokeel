// Port of DSH packages/llm/llm-deepseek/src/request-extensions.ts.
//
// Prepare plugin-contributed request fields and commit their delivery after
// HTTP acceptance.

package llmdeepseek

import (
	"encoding/json"
	"fmt"
	"slices"

	ext "github.com/zeokeel/zeokeel/packages/llm/deepseek-llm-api-extensions"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// preparedPayload is the HTTP payload and the commit to invoke only after a
// successful HTTP response.
type preparedPayload struct {
	payload []byte
	accept  func()
}

// prepareRequestExtensions merges contributions without replacing Messages
// fields. A rejected preparation or a base-field collision reports
// REQUEST_EXTENSION with the cause chain appended to the message. When the
// merged request fails to serialize, the payload is the base request alone
// and acceptance is a no-op. An acceptance failure is reported and does not
// fail the request.
func prepareRequestExtensions(
	body WireRequest, identity ext.DeepSeekLlmApiExtensionRequest,
	prepare func(request ext.DeepSeekLlmApiExtensionRequest) (*ext.PreparedDeepSeekLlmApiExtensions, error),
	onOmitted func(fields []string, err error), onUnaccepted func(err error),
) (preparedPayload, error) {
	base, err := body.MarshalJSON()
	if err != nil {
		return preparedPayload{}, err
	}
	var view map[string]any
	if err := json.Unmarshal(base, &view); err != nil {
		return preparedPayload{}, err
	}
	request := identity
	request.Body = view
	var extensions *ext.PreparedDeepSeekLlmApiExtensions
	if prepare != nil {
		extensions, err = prepare(request)
	} else {
		extensions = &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]ext.DeepSeekLlmApiJson{}}
	}
	if err != nil {
		return preparedPayload{}, llm.NewLlmError("DeepSeek request extension preparation failed: "+llm.ErrorChain(err), "REQUEST_EXTENSION", &llm.LlmErrorOptions{Cause: err})
	}
	if extensions == nil {
		extensions = &ext.PreparedDeepSeekLlmApiExtensions{Fields: map[string]ext.DeepSeekLlmApiJson{}}
	}
	fields := extensions.FieldNames
	if fields == nil {
		for name := range extensions.Fields {
			fields = append(fields, name)
		}
		slices.Sort(fields)
	}
	names := body.fieldNames()
	for _, field := range fields {
		if slices.Contains(names, field) {
			return preparedPayload{}, llm.NewLlmError(fmt.Sprintf("DeepSeek request extension field %s collides with the base request", mustJSJSON(field)), "REQUEST_EXTENSION", nil)
		}
	}
	writer := body.writer()
	for _, field := range fields {
		writer.field(field, extensions.Fields[field])
	}
	payload, err := writer.bytes()
	if err != nil {
		// A base request that cannot serialize fails above, before any field is reported as omitted.
		onOmitted(fields, err)
		return preparedPayload{payload: base, accept: func() {}}, nil
	}
	return preparedPayload{payload: payload, accept: func() {
		if err := extensions.Accept(); err != nil {
			onUnaccepted(err)
		}
	}}, nil
}
