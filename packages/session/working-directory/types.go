// Port of DSH packages/session/working-directory/src/types.ts.
//
// The `workingDirectory` Session projection value (for Client programs that
// read it) is a JSON string or null: the recorded directory of the Session
// for observations, or null when none is recorded. ProjectionView names it.

package workingdirectory

// ProjectionView is the `workingDirectory` wire view (nil = null).
type ProjectionView = *string
