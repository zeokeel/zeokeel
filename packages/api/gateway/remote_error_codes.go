// Port of DSH packages/api/gateway/src/remote-error-codes.ts.
//
// Gateway infrastructure failure codes merged into the shared Remote failure
// vocabulary. Every Gateway infrastructure failure carries
// TypertGatewayFaultDetails as its details: `{endpoint, field?}`.

package gateway

import "github.com/zeokeel/zeokeel/packages/typert/protocol"

// TypertGatewayErrorCode is a stable infrastructure or boundary failure code
// emitted before or after business execution.
type TypertGatewayErrorCode = string

// Gateway failure codes.
const (
	CodeAmbiguousEndpoint     TypertGatewayErrorCode = "gateway/ambiguous-endpoint"
	CodeArgumentsInvalid      TypertGatewayErrorCode = "gateway/arguments-invalid"
	CodeBindingInvalid        TypertGatewayErrorCode = "gateway/binding-invalid"
	CodeContextFailed         TypertGatewayErrorCode = "gateway/context-failed"
	CodeContextNotFound       TypertGatewayErrorCode = "gateway/context-not-found"
	CodeContextUnavailable    TypertGatewayErrorCode = "gateway/context-unavailable"
	CodeDefinitionUnavailable TypertGatewayErrorCode = "gateway/definition-unavailable"
	CodeInputInvalid          TypertGatewayErrorCode = "gateway/input-invalid"
	CodeInteractionsForbidden TypertGatewayErrorCode = "gateway/interactions-forbidden"
	CodeInvocationUnavailable TypertGatewayErrorCode = "gateway/invocation-unavailable"
	CodeLookupFailed          TypertGatewayErrorCode = "gateway/lookup-failed"
	CodeLookupNotFound        TypertGatewayErrorCode = "gateway/lookup-not-found"
	CodeLookupUnavailable     TypertGatewayErrorCode = "gateway/lookup-unavailable"
	CodeMethodUnavailable     TypertGatewayErrorCode = "gateway/method-unavailable"
	CodePeerDisposed          TypertGatewayErrorCode = "gateway/peer-disposed"
	CodeProtocol              TypertGatewayErrorCode = "gateway/protocol"
	CodeProviderMismatch      TypertGatewayErrorCode = "gateway/provider-mismatch"
	CodeResultInvalid         TypertGatewayErrorCode = "gateway/result-invalid"
	CodeServiceUnavailable    TypertGatewayErrorCode = "gateway/service-unavailable"
	CodeSignatureInvalid      TypertGatewayErrorCode = "gateway/signature-invalid"
	CodeUplinkOverflow        TypertGatewayErrorCode = "gateway/uplink-overflow"

	// CodeCancelled and CodeInternal are the shared Remote codes the Gateway
	// emits for aborted invocations and unclassified failures.
	CodeCancelled = protocol.CodeCancelled
	CodeInternal  = protocol.CodeInternal
	// CodeAccessDenied is remote-access's refusal code.
	CodeAccessDenied = "remote-access/denied"
)

// TypertGatewayFaultDetails are the wire details every Gateway infrastructure
// failure carries.
type TypertGatewayFaultDetails struct {
	// Endpoint is the canonical `<namespace>/<method>` endpoint.
	Endpoint string `json:"endpoint"`
	// Field is the affected wire field when the failure is field-specific.
	Field string `json:"field,omitempty"`
}
