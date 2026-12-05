// Port of DSH packages/experimental/client-ui-forge/src/branch-name.ts:
// branch-name rules and branch labels shared by the Host and the Client.

package clientuiforge

import (
	"strings"
)

// LOCAL_REF_PREFIX is the prefix of the full names of local branches.
const LOCAL_REF_PREFIX = "refs/heads/"

// REMOTE_REF_PREFIX is the prefix of the full names of remote-tracking branches.
const REMOTE_REF_PREFIX = "refs/remotes/"

// BranchNameProblem is why a name cannot be a new branch name.
type BranchNameProblem = string

// The rules a new branch name can break, in the order branchNameProblem
// tests them.
const (
	ProblemEmpty         BranchNameProblem = "empty"
	ProblemSpace         BranchNameProblem = "space"
	ProblemCharacter     BranchNameProblem = "character"
	ProblemLeadingDash   BranchNameProblem = "leading-dash"
	ProblemLeadingSlash  BranchNameProblem = "leading-slash"
	ProblemTrailingSlash BranchNameProblem = "trailing-slash"
	ProblemDoubleSlash   BranchNameProblem = "double-slash"
	ProblemDoubleDot     BranchNameProblem = "double-dot"
	ProblemTrailingDot   BranchNameProblem = "trailing-dot"
	ProblemAt            BranchNameProblem = "at"
	ProblemAtBrace       BranchNameProblem = "at-brace"
	ProblemDotSegment    BranchNameProblem = "dot-segment"
	ProblemLockSegment   BranchNameProblem = "lock-segment"
)

// isSpace is JavaScript's `\s`: tab, line and paragraph separators, form feed,
// space, and the Unicode space separators, plus the byte-order mark. Unlike Go's
// unicode.IsSpace it excludes U+0085.
func isSpace(char rune) bool {
	switch char {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return char >= 0x2000 && char <= 0x200a
}

// forbiddenInRef reports whether Git refuses char anywhere in a ref name: ASCII
// controls, `~ ^ : ? * [`, and the backslash.
func forbiddenInRef(char rune) bool {
	if char <= 0x1f || char == 0x7f || char == '\\' {
		return true
	}
	return strings.ContainsRune("~^:?*[", char)
}

// BranchNameProblemOf finds the first rule a new branch name breaks. The Host
// keeps `git check-ref-format` as the final check.
func BranchNameProblemOf(name string) BranchNameProblem {
	if len(name) == 0 {
		return ProblemEmpty
	}
	for _, char := range name {
		if isSpace(char) {
			return ProblemSpace
		}
	}
	for _, char := range name {
		if forbiddenInRef(char) {
			return ProblemCharacter
		}
	}
	if strings.HasPrefix(name, "-") {
		return ProblemLeadingDash
	}
	if strings.HasPrefix(name, "/") {
		return ProblemLeadingSlash
	}
	if strings.HasSuffix(name, "/") {
		return ProblemTrailingSlash
	}
	if strings.Contains(name, "//") {
		return ProblemDoubleSlash
	}
	if strings.Contains(name, "..") {
		return ProblemDoubleDot
	}
	if strings.HasSuffix(name, ".") {
		return ProblemTrailingDot
	}
	if name == "@" {
		return ProblemAt
	}
	if strings.Contains(name, "@{") {
		return ProblemAtBrace
	}
	segments := strings.Split(name, "/")
	for _, segment := range segments {
		if strings.HasPrefix(segment, ".") {
			return ProblemDotSegment
		}
	}
	for _, segment := range segments {
		if strings.HasSuffix(segment, ".lock") {
			return ProblemLockSegment
		}
	}
	return ""
}

// BranchLabel is the name a branch shows: a full local or remote-tracking
// branch name without its prefix; any other revision as it is.
func BranchLabel(ref string) string {
	for _, prefix := range []string{LOCAL_REF_PREFIX, REMOTE_REF_PREFIX} {
		if strings.HasPrefix(ref, prefix) && len(ref) > len(prefix) {
			return ref[len(prefix):]
		}
	}
	return ref
}

// IsRemoteRef reports whether a revision is the full name of a remote-tracking
// branch, which a worktree creation fetches first.
func IsRemoteRef(ref string) bool {
	return strings.HasPrefix(ref, REMOTE_REF_PREFIX) && len(ref) > len(REMOTE_REF_PREFIX)
}
