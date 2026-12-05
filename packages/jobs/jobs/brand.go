// Port of DSH packages/jobs/jobs/src/brand.ts.
//
// Job identities, independent of the registry implementation.

package jobs

// JobID identifies one job across registry lifetimes. The registry generates
// `<kind>-<short-uuid>`; access still requires owner authorization.
type JobID = string
