// Port of DSH packages/schedule/schedule/src/cleanup-failure.ts.

package schedule

// RethrowAfterCleanup runs the remaining cleanup without replacing the
// original failure.
//
// The returned error is always the original failure, or the
// SOURCE_DISPOSAL_FAILED failure carrying both when cleanup also failed.
func RethrowAfterCleanup(original error, cleanup func() error) error {
	if cleanup != nil {
		if cleanupErr := cleanup(); cleanupErr != nil {
			return newSourceErrorCause(
				"Schedule cleanup failed after another failure; cleanup may be incomplete.",
				SourceDisposalFailed, &sourceAggregate{Errors: []error{original, cleanupErr}})
		}
	}
	return original
}
