// Port of DSH packages/experimental/forge-gitlab/src/diff.ts.
//
// Merge request patches pinned to one head through MR diff versions, and
// comparisons of two commits.

package forgegitlab

import (
	"context"
	"regexp"
	"sort"
	"strings"

	forge "github.com/zeokeel/zeokeel/packages/experimental/forge"
)

// commitPattern matches a full SHA-1 or SHA-256 object name.
var commitPattern = regexp.MustCompile(`(?i)^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// IsCommit reports whether value is a full 40- or 64-digit hexadecimal commit.
func IsCommit(value string) bool { return commitPattern.MatchString(value) }

// DiffVersion is one MR diff version: the head, merge base, and target tip
// GitLab recorded for one push.
type DiffVersion struct {
	ID             int
	HeadCommitSha  string
	BaseCommitSha  string
	StartCommitSha string
	// RealSize is the file count GitLab lists, with a `+` when the version
	// changes more files than it lists.
	RealSize *string
}

// DiffFileNode is one changed file as GitLab lists it.
type DiffFileNode struct {
	OldPath     string
	NewPath     string
	AMode       *string
	BMode       *string
	NewFile     bool
	RenamedFile bool
	DeletedFile bool
	Diff        string
	Collapsed   *bool
	TooLarge    *bool
}

// ReadText reads the text of a file at a commit, for files whose diff GitLab
// left out.
type ReadText func(commit, path string) (string, *forge.ForgeFailure, error)

// parseDiffVersion validates one diff version.
func parseDiffVersion(value any) (DiffVersion, bool) {
	record, ok := asObject(value)
	if !ok {
		return DiffVersion{}, false
	}
	id, ok := record.requiredInteger("id")
	if !ok {
		return DiffVersion{}, false
	}
	head, ok := record.requiredString("head_commit_sha")
	if !ok {
		return DiffVersion{}, false
	}
	base, ok := record.requiredString("base_commit_sha")
	if !ok {
		return DiffVersion{}, false
	}
	start, ok := record.requiredString("start_commit_sha")
	if !ok {
		return DiffVersion{}, false
	}
	realSize, ok := record.nullableOptionalString("real_size")
	if !ok {
		return DiffVersion{}, false
	}
	return DiffVersion{ID: id, HeadCommitSha: head, BaseCommitSha: base, StartCommitSha: start, RealSize: realSize}, true
}

// parseDiffVersionList validates the diff version listing.
func parseDiffVersionList(value any) ([]DiffVersion, bool) {
	list, ok := value.([]any)
	if !ok {
		return nil, false
	}
	versions := make([]DiffVersion, 0, len(list))
	for _, entry := range list {
		version, ok := parseDiffVersion(entry)
		if !ok {
			return nil, false
		}
		versions = append(versions, version)
	}
	return versions, true
}

// parseDiffFile validates one changed file.
func parseDiffFile(value any) (DiffFileNode, bool) {
	record, ok := asObject(value)
	if !ok {
		return DiffFileNode{}, false
	}
	oldPath, ok := record.requiredString("old_path")
	if !ok {
		return DiffFileNode{}, false
	}
	newPath, ok := record.requiredString("new_path")
	if !ok {
		return DiffFileNode{}, false
	}
	aMode, ok := record.nullableString("a_mode")
	if !ok {
		return DiffFileNode{}, false
	}
	bMode, ok := record.nullableString("b_mode")
	if !ok {
		return DiffFileNode{}, false
	}
	newFile, ok := record.requiredBoolean("new_file")
	if !ok {
		return DiffFileNode{}, false
	}
	renamed, ok := record.requiredBoolean("renamed_file")
	if !ok {
		return DiffFileNode{}, false
	}
	deleted, ok := record.requiredBoolean("deleted_file")
	if !ok {
		return DiffFileNode{}, false
	}
	diff, ok := record.requiredString("diff")
	if !ok {
		return DiffFileNode{}, false
	}
	collapsed, ok := record.optionalBoolean("collapsed")
	if !ok {
		return DiffFileNode{}, false
	}
	tooLarge, ok := record.optionalBoolean("too_large")
	if !ok {
		return DiffFileNode{}, false
	}
	return DiffFileNode{
		OldPath: oldPath, NewPath: newPath, AMode: aMode, BMode: bMode, NewFile: newFile,
		RenamedFile: renamed, DeletedFile: deleted, Diff: diff, Collapsed: collapsed, TooLarge: tooLarge,
	}, true
}

// NewestVersion finds the newest diff version of a merge request and checks that
// it is at headSha. GitLab records a version for every push, so the newest
// version's head is the merge request's head once GitLab has processed the push.
func NewestVersion(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, headSha string) (DiffVersion, *forge.ForgeFailure, error) {
	path, err := MergeRequestPath(ref)
	if err != nil {
		return DiffVersion{}, nil, err
	}
	read := api.Rest(ctx, ref.Repository.Host, path+"/versions?per_page=1")
	if read.Err != nil {
		return DiffVersion{}, nil, read.Err
	}
	if !read.OK {
		return DiffVersion{}, read.Failure, nil
	}
	versions, ok := parseDiffVersionList(read.Body)
	if !ok {
		return DiffVersion{}, unavailable("unexpected GitLab response to the diff version listing"), nil
	}
	if len(versions) == 0 {
		return DiffVersion{}, &forge.ForgeFailure{Code: forge.FailureStale,
			Message: "merge request " + jsInt(ref.Number) + " has no diff version yet"}, nil
	}
	newest := versions[0]
	if jsLower(newest.HeadCommitSha) != jsLower(headSha) {
		return DiffVersion{}, &forge.ForgeFailure{Code: forge.FailureStale,
			Message: "the merge request head moved from " + headSha + " to " + newest.HeadCommitSha}, nil
	}
	return newest, nil, nil
}

// VersionPatch reads the patch of one diff version, the changes from its merge
// base to its head.
func VersionPatch(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, version DiffVersion, readText ReadText) (string, *forge.ForgeFailure, error) {
	if version.RealSize != nil && strings.HasSuffix(*version.RealSize, "+") {
		return "", &forge.ForgeFailure{Code: forge.FailureTooLarge,
			Message: "merge request " + jsInt(ref.Number) + " changes more files than GitLab lists"}, nil
	}
	path, err := MergeRequestPath(ref)
	if err != nil {
		return "", nil, err
	}
	read := api.Rest(ctx, ref.Repository.Host, path+"/versions/"+jsInt(version.ID)+"?unidiff=true")
	if read.Err != nil {
		return "", nil, read.Err
	}
	if !read.OK {
		return "", read.Failure, nil
	}
	files, ok := parseDiffFileList(read.Body)
	if !ok {
		return "", unavailable("unexpected GitLab response to the diff version"), nil
	}
	return assemble(ctx, files, version.BaseCommitSha, version.HeadCommitSha, readText)
}

// parseDiffFileList validates an answer that holds `diffs`.
func parseDiffFileList(body any) ([]DiffFileNode, bool) {
	record, ok := asObject(body)
	if !ok {
		return nil, false
	}
	list, ok := record.requiredArray("diffs")
	if !ok {
		return nil, false
	}
	files := make([]DiffFileNode, 0, len(list))
	for _, entry := range list {
		file, ok := parseDiffFile(entry)
		if !ok {
			return nil, false
		}
		files = append(files, file)
	}
	return files, true
}

// ComparePatch reads the changes from commit base to commit head in the merge
// request's project.
func ComparePatch(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, base, head string, readText ReadText) (string, *forge.ForgeFailure, error) {
	project, err := CheckedProject(ref)
	if err != nil {
		return "", nil, err
	}
	read := api.Rest(ctx, ref.Repository.Host, "projects/"+jsEncodeURIComponent(project)+
		"/repository/compare?from="+base+"&to="+head+"&unidiff=true")
	if read.Err != nil {
		return "", nil, read.Err
	}
	if !read.OK {
		return "", read.Failure, nil
	}
	record, ok := asObject(read.Body)
	if !ok {
		return "", unavailable("unexpected GitLab response to the comparison"), nil
	}
	list, ok := record.requiredArray("diffs")
	if !ok {
		return "", unavailable("unexpected GitLab response to the comparison"), nil
	}
	files := make([]DiffFileNode, 0, len(list))
	for _, entry := range list {
		file, ok := parseDiffFile(entry)
		if !ok {
			return "", unavailable("unexpected GitLab response to the comparison"), nil
		}
		files = append(files, file)
	}
	timeout, ok := record.optionalBoolean("compare_timeout")
	if !ok {
		return "", unavailable("unexpected GitLab response to the comparison"), nil
	}
	if timeout != nil && *timeout {
		return "", &forge.ForgeFailure{Code: forge.FailureTooLarge,
			Message: "GitLab stopped comparing " + base + " with " + head}, nil
	}
	return assemble(ctx, files, base, head, readText)
}

// VersionFileDiff is one changed file of a diff version with its diff, which
// GitLab's own diff or a comparison of its texts supplies.
type VersionFileDiff struct {
	OldPath string
	NewPath string
	// Diff is the unified diff of the file, with `---` and `+++` lines when it
	// was compared from the texts.
	Diff string
}

// VersionFileDiffs reads the changed files of one diff version with the diff of
// each, comparing a file GitLab collapsed or found too large from its texts at
// the version's merge base and head. It returns false when GitLab did not list
// them or a file's text could not be read.
func VersionFileDiffs(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, version int, readText ReadText) ([]VersionFileDiff, bool, error) {
	path, err := MergeRequestPath(ref)
	if err != nil {
		return nil, false, err
	}
	read := api.Rest(ctx, ref.Repository.Host, path+"/versions/"+jsInt(version)+"?unidiff=true")
	if read.Err != nil {
		return nil, false, read.Err
	}
	if !read.OK {
		return nil, false, nil
	}
	record, ok := asObject(read.Body)
	if !ok {
		return nil, false, nil
	}
	base, okBase := record.requiredString("base_commit_sha")
	head, okHead := record.requiredString("head_commit_sha")
	list, okList := record.requiredArray("diffs")
	if !okBase || !okHead || !okList {
		return nil, false, nil
	}
	files := make([]DiffFileNode, 0, len(list))
	for _, entry := range list {
		file, ok := parseDiffFile(entry)
		if !ok {
			return nil, false, nil
		}
		files = append(files, file)
	}
	diffs := make([]VersionFileDiff, 0, len(files))
	for _, file := range files {
		diff, failure, err := fileDiff(ctx, file, base, head, readText)
		if err != nil {
			return nil, false, err
		}
		if failure != nil {
			return nil, false, nil
		}
		diffs = append(diffs, VersionFileDiff{OldPath: file.OldPath, NewPath: file.NewPath, Diff: diff})
	}
	return diffs, true, nil
}

// assemble joins GitLab's per-file diffs into one unified patch with Git's
// headers, ordered by path as GitLab's raw patch is. A file whose diff GitLab
// collapsed or found too large, which it returns empty, is compared here from
// its text at both commits.
func assemble(ctx context.Context, files []DiffFileNode, base, head string, readText ReadText) (string, *forge.ForgeFailure, error) {
	ordered := append([]DiffFileNode{}, files...)
	// GitLab lists a version's files in its own order; its raw patch, like
	// Git's, orders them by path.
	sort.SliceStable(ordered, func(left, right int) bool {
		return jsCompareUTF16(ordered[left].OldPath+"\x00"+ordered[left].NewPath,
			ordered[right].OldPath+"\x00"+ordered[right].NewPath) < 0
	})
	var parts strings.Builder
	for _, file := range ordered {
		header := []string{"diff --git a/" + file.OldPath + " b/" + file.NewPath}
		switch {
		case file.NewFile:
			header = append(header, "new file mode "+stringOr(file.BMode, "100644"))
		case file.DeletedFile:
			header = append(header, "deleted file mode "+stringOr(file.AMode, "100644"))
		case file.AMode != nil && file.BMode != nil && *file.AMode != *file.BMode:
			header = append(header, "old mode "+*file.AMode, "new mode "+*file.BMode)
		}
		if file.RenamedFile {
			header = append(header, "rename from "+file.OldPath, "rename to "+file.NewPath)
		}
		body, failure, err := fileDiff(ctx, file, base, head, readText)
		if err != nil {
			return "", nil, err
		}
		if failure != nil {
			return "", failure, nil
		}
		parts.WriteString(strings.Join(header, "\n"))
		parts.WriteString("\n")
		parts.WriteString(body)
		if body != "" && !strings.HasSuffix(body, "\n") {
			parts.WriteString("\n")
		}
	}
	return parts.String(), nil, nil
}

// stringOr is value, or fallback when value is nil.
func stringOr(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

// fileDiff is GitLab's diff of one file, or for a file it collapsed or found too
// large, which it returns empty, a comparison of its texts.
func fileDiff(ctx context.Context, file DiffFileNode, base, head string, readText ReadText) (string, *forge.ForgeFailure, error) {
	if file.Diff == "" && ((file.Collapsed != nil && *file.Collapsed) || (file.TooLarge != nil && *file.TooLarge)) {
		return compareTexts(ctx, file, base, head, readText)
	}
	return file.Diff, nil, nil
}

// compareTexts compares one file's text at both commits as the `---`, `+++`,
// and hunk lines of a patch.
func compareTexts(ctx context.Context, file DiffFileNode, base, head string, readText ReadText) (string, *forge.ForgeFailure, error) {
	before := ""
	if !file.NewFile {
		text, failure, err := readText(base, file.OldPath)
		if err != nil {
			return "", nil, err
		}
		if failure != nil {
			return "", failure, nil
		}
		before = text
	}
	after := ""
	if !file.DeletedFile {
		text, failure, err := readText(head, file.NewPath)
		if err != nil {
			return "", nil, err
		}
		if failure != nil {
			return "", failure, nil
		}
		after = text
	}
	oldName := "a/" + file.OldPath
	newName := "b/" + file.NewPath
	if file.NewFile {
		oldName = "/dev/null"
	}
	if file.DeletedFile {
		newName = "/dev/null"
	}
	if strings.ContainsRune(before, 0) || strings.ContainsRune(after, 0) {
		return "Binary files " + oldName + " and " + newName + " differ\n", nil, nil
	}
	return TextPatch(oldName, newName, before, after), nil, nil
}

// TextPatch compares two texts as the `---`, `+++`, and hunk lines of a patch
// with three lines of context.
func TextPatch(oldName, newName, before, after string) string {
	return textPatch(oldName, newName, before, after)
}

// MergeBaseOf reads the merge base of two commits in the merge request's
// project.
func MergeBaseOf(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, base, head string) (string, *forge.ForgeFailure, error) {
	project, err := CheckedProject(ref)
	if err != nil {
		return "", nil, err
	}
	read := api.Rest(ctx, ref.Repository.Host, "projects/"+jsEncodeURIComponent(project)+
		"/repository/merge_base?refs[]="+base+"&refs[]="+head)
	if read.Err != nil {
		return "", nil, read.Err
	}
	if !read.OK {
		return "", read.Failure, nil
	}
	record, ok := asObject(read.Body)
	if !ok {
		return "", unavailable("GitLab named no full merge base commit"), nil
	}
	id, ok := record.requiredString("id")
	if !ok || !IsCommit(id) {
		return "", unavailable("GitLab named no full merge base commit"), nil
	}
	return id, nil, nil
}

// FileTextOf reads the text of a file at a commit.
func FileTextOf(ctx context.Context, api *GitLabApi, ref forge.ChangeRequestRef, commit, path string) (string, *forge.ForgeFailure, error) {
	project, err := CheckedProject(ref)
	if err != nil {
		return "", nil, err
	}
	return api.RestText(ctx, ref.Repository.Host, "projects/"+jsEncodeURIComponent(project)+
		"/repository/files/"+jsEncodeURIComponent(path)+"/raw?ref="+commit)
}
