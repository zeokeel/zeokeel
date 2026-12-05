// Port of DSH packages/connector/upstream-skills/src/types.ts.
//
// The pinned upstream files of an entry skill, its registration, and the
// handle its plugin waits for them through.

package upstreamskills

// UpstreamSkillSelection is which files of a GitHub repository an upstream
// skill set keeps.
type UpstreamSkillSelection struct {
	// Repository is `<owner>/<repository>` on GitHub.
	Repository string `json:"repository"`
	// Commit is the full commit id whose archive holds the files.
	Commit string `json:"commit"`
	// Directory is the kept directory relative to the repository root,
	// without a trailing slash; every regular file under it is kept.
	Directory string `json:"directory"`
	// Exclude lists files under Directory that are not kept, relative to the
	// repository root.
	Exclude []string `json:"exclude"`
	// License is the license file kept beside the directory.
	License string `json:"license"`
}

// UpstreamSkillSet is a selection pinned by the total size and the digest of
// its kept files.
type UpstreamSkillSet struct {
	UpstreamSkillSelection
	// Bytes is the total bytes of the kept files; reading an archive stops
	// once its kept files exceed it.
	Bytes int64 `json:"bytes"`
	// Sha256 is the lowercase hexadecimal SHA-256 digest of the kept files'
	// sorted paths and contents.
	Sha256 string `json:"sha256"`
}

// UpstreamSkillsRegistration is one plugin's packaged entry skill and the
// upstream files it indexes.
type UpstreamSkillsRegistration struct {
	// Name is the skill provider's name, also the directory under
	// `$DSH_HOME/cache` that receives the download.
	Name string
	// Entry is the absolute path of the packaged entry `SKILL.md`.
	Entry string
	// Set is the pinned upstream files.
	Set UpstreamSkillSet
	// SkillsDir is the plugin's configured directory holding the kept files at
	// their repository paths ("" = undefined); when set, nothing is downloaded.
	SkillsDir string
}
