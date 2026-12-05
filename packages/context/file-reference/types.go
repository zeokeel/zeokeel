// Port of DSH packages/context/file-reference/src/types.ts.
//
// Public file-reference discovery and mention-token records.

package filereference

// ActiveAtToken is the active `@` token ending at the editor cursor.
type ActiveAtToken struct {
	// Prefix is the complete token replaced when the user accepts a completion.
	Prefix string `json:"prefix"`
	// Query is the path query after `@` or `@"`.
	Query string `json:"query"`
	// Quoted is whether the user opened a quoted path.
	Quoted bool `json:"quoted"`
}

// Candidate kinds.
const (
	KindFile      = "file"
	KindDirectory = "directory"
)

// FileReferenceCandidate is one path-only completion candidate inside the
// target session cwd.
type FileReferenceCandidate struct {
	// Path is the user-facing path accepted by normal prompts and filesystem tools.
	Path string `json:"path"`
	// Kind is `file` or `directory`: directories keep completion open; files
	// finish the mention.
	Kind string `json:"kind"`
}
