// Port of DSH packages/llm/llm/src/adapter-failure.ts.
//
// Normalization for values thrown (returned or panicked) by a final LLM
// adapter boundary.

package llm

import (
	"fmt"
	"math"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// LlmFailureCarrier is implemented by errors that carry serializable failure
// facts (DSH: an own data property `failure`). *LlmError implements it.
type LlmFailureCarrier interface {
	error
	LlmFailure() LlmFailure
}

// NormalizeLlmFailure detaches serializable provider facts from a value an
// adapter returned or panicked with.
func NormalizeLlmFailure(value any) LlmFailure {
	err, isError := value.(error)
	if !isError || err == nil {
		err = dsherror.New(thrownMessage(value), "UNKNOWN", nil)
	}
	// Trust carried facts only when they validate and agree with the error's
	// own code.
	if carrier, ok := err.(LlmFailureCarrier); ok {
		if carried, valid := failureSnapshot(safeFailure(carrier)); valid && carried.Code == ownErrorCode(err) {
			return carried
		}
	}
	return LlmFailure{Message: errorMessage(err), Code: harnessErrorCode(err)}
}

func safeFailure(carrier LlmFailureCarrier) (failure *LlmFailure) {
	defer func() {
		if recover() != nil {
			failure = nil
		}
	}()
	value := carrier.LlmFailure()
	return &value
}

func thrownMessage(value any) (message string) {
	defer func() {
		if recover() != nil {
			message = "LLM adapter failed"
		}
	}()
	if value == nil {
		return "undefined"
	}
	message = fmt.Sprint(value)
	if message == "" {
		return "LLM adapter failed"
	}
	return message
}

func ownErrorCode(err error) (code string) {
	defer func() {
		if recover() != nil {
			code = ""
		}
	}()
	if coded, ok := err.(dsherror.Coded); ok {
		return coded.ErrorCode()
	}
	return ""
}

// failureSnapshot validates and detaches a failure payload.
func failureSnapshot(failure *LlmFailure) (LlmFailure, bool) {
	if failure == nil || failure.Message == "" || failure.Code == "" {
		return LlmFailure{}, false
	}
	if failure.Status != nil && (*failure.Status < 100 || *failure.Status > 599) {
		return LlmFailure{}, false
	}
	if failure.ProviderRetryAfterMs != nil {
		delay := *failure.ProviderRetryAfterMs
		if math.IsNaN(delay) || math.IsInf(delay, 0) || delay <= 0 {
			return LlmFailure{}, false
		}
	}
	if failure.OffloadImages != nil && (*failure.OffloadImages <= 0 || *failure.OffloadImages > maxSafeInteger) {
		return LlmFailure{}, false
	}
	return cloneFailure(*failure), true
}

func cloneFailure(failure LlmFailure) LlmFailure {
	out := LlmFailure{Message: failure.Message, Code: failure.Code, RequestID: failure.RequestID}
	if failure.Status != nil {
		status := *failure.Status
		out.Status = &status
	}
	if failure.ProviderRetryAfterMs != nil {
		delay := *failure.ProviderRetryAfterMs
		out.ProviderRetryAfterMs = &delay
	}
	if failure.OffloadImages != nil {
		count := *failure.OffloadImages
		out.OffloadImages = &count
	}
	return out
}

func errorMessage(err error) (message string) {
	defer func() {
		if recover() != nil {
			message = "LLM adapter failed"
		}
	}()
	message = err.Error()
	if message == "" {
		return "LLM adapter failed"
	}
	return message
}

// harnessErrorCode trusts only Harness-owned codes; third-party codes are
// not this taxonomy.
func harnessErrorCode(err error) string {
	if code := ownErrorCode(err); code != "" {
		return code
	}
	return "UNKNOWN"
}

const maxSafeInteger = 1<<53 - 1
