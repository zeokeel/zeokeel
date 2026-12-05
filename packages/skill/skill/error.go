// Port of DSH packages/skill/skill/src/error.ts.
//
// Typed skill failures shared by the registry, providers, and the `skill` tool.

package skill

import (
	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

// SkillErrorCode is one SkillError code.
type SkillErrorCode = string

// Every SkillError code:
//   - SKILL_NOT_FOUND: no visible skill has the name, or it disappeared; the model picks another skill.
//   - SKILL_NOT_MODEL_INVOCABLE: the skill exists but its invocation policy excludes model calls.
//   - SKILL_INVALID_DEFINITION: a provider returned a candidate, definition, or catalog observation that violates the registry contract.
//   - SKILL_READ_FAILED: reading a skill file failed for a reason other than its absence; Cause is the original error.
const (
	SKILL_NOT_FOUND           SkillErrorCode = "SKILL_NOT_FOUND"
	SKILL_NOT_MODEL_INVOCABLE SkillErrorCode = "SKILL_NOT_MODEL_INVOCABLE"
	SKILL_INVALID_DEFINITION  SkillErrorCode = "SKILL_INVALID_DEFINITION"
	SKILL_READ_FAILED         SkillErrorCode = "SKILL_READ_FAILED"
)

// SKILL_ERROR_CODES lists every SkillError code (DSH order).
var SKILL_ERROR_CODES = []SkillErrorCode{SKILL_NOT_FOUND, SKILL_NOT_MODEL_INVOCABLE, SKILL_INVALID_DEFINITION, SKILL_READ_FAILED}

// SkillError is a typed skill failure; Code is one of SKILL_ERROR_CODES.
type SkillError struct {
	*dsherror.HarnessError
}

// NewSkillError builds a SkillError (DSH `new SkillError(message, code, { cause })`).
func NewSkillError(message string, code SkillErrorCode, cause error) *SkillError {
	return &SkillError{HarnessError: dsherror.Named("SkillError", message, code, cause)}
}

// Unwrap exposes the HarnessError (and through it the cause).
func (e *SkillError) Unwrap() error { return e.HarnessError }
