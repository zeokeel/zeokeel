// Port of DSH packages/jobs/jobs/src/error.ts.
//
// Machine-routable background-job failures.

package jobs

import dsherror "github.com/zeokeel/zeokeel/packages/util/error"

// Every JobError code:
//   - JOB_CONTROLLER_UNAVAILABLE — the jobs service is composed but no
//     attached job controller serves the job's owner.
//   - JOB_NOT_FOUND — the job id names no listed job.
//   - JOB_FOREIGN_SESSION — the job belongs to another Session.
//   - JOB_OWNER_NOT_LIVE — the owning Agent is no longer live.
//   - JOB_OWNER_REGISTRY_UNAVAILABLE — a job names an owner, but the
//     composition has no Agent registry to resolve it.
//   - JOB_LIMIT_REACHED — the registry's configured job limit is reached.
const (
	JOB_CONTROLLER_UNAVAILABLE     JobErrorCode = "JOB_CONTROLLER_UNAVAILABLE"
	JOB_NOT_FOUND                  JobErrorCode = "JOB_NOT_FOUND"
	JOB_FOREIGN_SESSION            JobErrorCode = "JOB_FOREIGN_SESSION"
	JOB_OWNER_NOT_LIVE             JobErrorCode = "JOB_OWNER_NOT_LIVE"
	JOB_OWNER_REGISTRY_UNAVAILABLE JobErrorCode = "JOB_OWNER_REGISTRY_UNAVAILABLE"
	JOB_LIMIT_REACHED              JobErrorCode = "JOB_LIMIT_REACHED"
)

// JOB_ERROR_CODES lists every JobErrorCode in DSH order.
var JOB_ERROR_CODES = []JobErrorCode{
	JOB_CONTROLLER_UNAVAILABLE,
	JOB_NOT_FOUND,
	JOB_FOREIGN_SESSION,
	JOB_OWNER_NOT_LIVE,
	JOB_OWNER_REGISTRY_UNAVAILABLE,
	JOB_LIMIT_REACHED,
}

// JobErrorCode is one code from JOB_ERROR_CODES.
type JobErrorCode = string

// JobError is a background-job failure carrying a stable JobErrorCode.
type JobError struct {
	*dsherror.HarnessError
}

// Unwrap exposes the HarnessError so errors.As finds both layers.
func (e *JobError) Unwrap() error { return e.HarnessError }

// NewJobError builds a JobError (DSH `new JobError(message, code, { cause })`);
// cause may be nil.
func NewJobError(message string, code JobErrorCode, cause error) *JobError {
	return &JobError{dsherror.Named("JobError", message, code, cause)}
}
