// Port of DSH packages/util/plugin-detail/src/types.ts (also exported as the
// `@deepseek-ai/dsh-plugin-detail/types` subpath).
//
// Plugin detail records that Remote methods and their clients share.

package plugindetail

// DetailFailureReason says why a detail document or one of its images cannot
// be read: `too-large` beyond a size limit, `network` when a source cannot be
// reached, `denied` when Git refuses the repository with the user's
// credentials, `git-unavailable` when a repository must be cloned and Git
// cannot run, and `invalid` for a malformed locale file or `meta.detail`, or a
// named file that does not exist.
type DetailFailureReason string

// Detail failure reasons.
const (
	ReasonTooLarge       DetailFailureReason = "too-large"
	ReasonNetwork        DetailFailureReason = "network"
	ReasonDenied         DetailFailureReason = "denied"
	ReasonGitUnavailable DetailFailureReason = "git-unavailable"
	ReasonInvalid        DetailFailureReason = "invalid"
)

// NpmFileSource is a public CDN that serves single files of published npm
// package versions.
type NpmFileSource string

// npm file CDNs.
const (
	SourceJsdelivr  NpmFileSource = "jsdelivr"
	SourceUnpkg     NpmFileSource = "unpkg"
	SourceNpmmirror NpmFileSource = "npmmirror"
)
