// Port of DSH packages/fs/tool-fs/src/patch/preflight.ts.
//
// Read-only simulation of patch effects; no internal read establishes model
// observation.

package toolfs

import (
	"fmt"
	"strings"
	"unicode/utf8"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

type simulatedFile struct {
	exists  bool
	info    *dshfs.FsInfo
	content *string
	touched bool
}

type preflight struct {
	env         patchEnv
	policy      *sandbox.SandboxExecutionPolicy
	failurePath string
	states      map[dshfs.FsTargetKey]*simulatedFile
}

func (p *preflight) state(target dshfs.FsTarget) (*simulatedFile, error) {
	if known, ok := p.states[target.TargetKey]; ok {
		return known, nil
	}
	info, err := p.env.fs.Stat(p.env.exec.Signal, target)
	if err != nil {
		return nil, err
	}
	state := &simulatedFile{exists: info != nil, info: info}
	p.states[target.TargetKey] = state
	return state, nil
}

func (p *preflight) regular(state *simulatedFile, target dshfs.FsTarget) error {
	if state.info != nil && state.info.Type != "file" {
		return dshfs.NewFsError(`cannot modify "`+target.DisplayPath+`": not a regular file`, "FS_NOT_REGULAR_FILE", nil)
	}
	return nil
}

func infoVersion(info *dshfs.FsInfo) (dshfs.FsVersion, bool) {
	if info == nil {
		return "", false
	}
	return info.Version, true
}

func (p *preflight) source(state *simulatedFile, target dshfs.FsTarget, kind string) error {
	var intent *dshfs.FsVersion
	if !state.touched {
		intentKind := "edit"
		if kind == "delete" {
			intentKind = "delete"
		}
		var err error
		intent, err = sourceIntent(p.env.exec.Signal, p.env.ctx, p.env.exec, target, intentKind)
		if err != nil {
			return err
		}
	}
	if !state.exists {
		return dshfs.NewFsError(fmt.Sprintf(`cannot %s "%s": not found`, kind, target.DisplayPath), "FS_NOT_FOUND", nil)
	}
	if err := p.regular(state, target); err != nil {
		return err
	}
	if intent != nil {
		if version, ok := infoVersion(state.info); !ok || version != *intent {
			return dshfs.NewFsError(fmt.Sprintf(`cannot %s "%s": file changed since it was read`, kind, target.DisplayPath), "FS_STALE_VERSION", nil)
		}
	}
	return nil
}

func (p *preflight) destination(state *simulatedFile, target dshfs.FsTarget) error {
	var intent *dshfs.FsWriteIntent
	if !state.touched {
		var err error
		intent, err = destinationIntent(p.env.exec.Signal, p.env.ctx, p.env.exec, target)
		if err != nil {
			return err
		}
	}
	if err := p.regular(state, target); err != nil {
		return err
	}
	if intent != nil && intent.Kind == "createIfAbsent" && state.exists {
		return dshfs.NewFsError(`cannot overwrite existing "`+target.DisplayPath+`" without reading it first`, "FS_NOT_OBSERVED", nil)
	}
	if intent != nil && intent.Kind == "replaceIfVersion" {
		if version, ok := infoVersion(state.info); !state.exists || !ok || version != intent.Version {
			return dshfs.NewFsError(`cannot write "`+target.DisplayPath+`": file changed since it was read`, "FS_STALE_VERSION", nil)
		}
	}
	return nil
}

func (p *preflight) content(state *simulatedFile, target dshfs.FsTarget) (string, error) {
	if state.content == nil {
		text, err := p.env.fs.ReadText(p.env.exec.Signal, target)
		if err != nil {
			return "", err
		}
		if strings.Contains(text, "\x00") {
			return "", dshfs.NewFsError(`cannot patch "`+target.DisplayPath+`": binary file`, "FS_NOT_TEXT", nil)
		}
		normalized := strings.ReplaceAll(text, "\r\n", "\n")
		state.content = &normalized
	}
	return *state.content, nil
}

func (p *preflight) publish(target dshfs.FsTarget, content *string) {
	p.states[target.TargetKey] = &simulatedFile{exists: content != nil, touched: true, content: content}
}

// check simulates one operation; a filesystem refusal becomes the
// operation's failure.
func (p *preflight) check(operation *plannedOperation) (*PatchFailure, error) {
	p.failurePath = operation.target.DisplayPath
	failure, err := p.simulate(operation)
	if err != nil {
		fsErr, ok := asFsError(err)
		if !ok {
			return nil, err
		}
		mapped := patchFailure(p.env.sandbox, p.policy, fsErr, p.failurePath)
		return &mapped, nil
	}
	return failure, nil
}

func (p *preflight) simulate(operation *plannedOperation) (*PatchFailure, error) {
	if operation.kind == "move" && operation.target.TargetKey == operation.destination.TargetKey {
		return nil, dshfs.NewFsError(`cannot move "`+operation.target.DisplayPath+`" to itself`, "FS_SAME_TARGET", nil)
	}
	if operation.kind == "delete" || operation.kind == "move" {
		options, err := sessionResolveOptions(p.env.ctx, p.env.exec)
		if err != nil {
			return nil, err
		}
		info, err := p.env.fs.Lstat(p.env.exec.Signal, operation.rawPath, options)
		if err != nil {
			return nil, err
		}
		if info != nil && info.Type == "symlink" {
			return &PatchFailure{Code: "PATCH_SYMLINK_SOURCE",
				Message: fmt.Sprintf(`cannot %s "%s": path is a symbolic link — operate on its target path instead`, operation.kind, operation.target.DisplayPath)}, nil
		}
	}
	state, err := p.state(operation.target)
	if err != nil {
		return nil, err
	}
	switch operation.kind {
	case "add":
		if err := p.destination(state, operation.target); err != nil {
			return nil, err
		}
		content := operation.content
		p.publish(operation.target, &content)
		return nil, nil
	case "delete":
		if err := p.source(state, operation.target, "delete"); err != nil {
			return nil, err
		}
		p.publish(operation.target, nil)
		return nil, nil
	}
	kind := "edit"
	if operation.kind == "move" {
		kind = "move"
	}
	if err := p.source(state, operation.target, kind); err != nil {
		return nil, err
	}
	if operation.kind == "move" {
		p.failurePath = operation.destination.DisplayPath
		destination, err := p.state(operation.destination)
		if err != nil {
			return nil, err
		}
		if err := p.destination(destination, operation.destination); err != nil {
			return nil, err
		}
		p.failurePath = operation.target.DisplayPath
	}
	text, err := p.content(state, operation.target)
	if err != nil {
		return nil, err
	}
	result := fspatch.ApplyHunks(text, operation.hunks)
	if !result.OK {
		first := ""
		if len(result.Failure.Pattern) > 0 {
			first = result.Failure.Pattern[0]
		}
		preview := first
		if utf8.RuneCountInString(first) > 80 {
			preview = string([]rune(first)[:80]) + "…"
		}
		return &PatchFailure{Code: "FS_PATCH_MISMATCH", HunkLine: result.Failure.HunkLineNumber,
			Message: fmt.Sprintf(`cannot patch "%s": hunk at patch line %d (%s) does not match — %s`,
				operation.target.DisplayPath, result.Failure.HunkLineNumber, result.Failure.Stage, preview)}, nil
	}
	after := result.After
	if operation.kind == "move" {
		p.publish(operation.destination, &after)
		p.publish(operation.target, nil)
	} else {
		p.publish(operation.target, &after)
	}
	return nil, nil
}

// preflightPatch collects every independent preflight refusal while
// simulating only admitted operations.
func preflightPatch(env patchEnv, policy *sandbox.SandboxExecutionPolicy, operations []*plannedOperation) ([]PatchRefusal, error) {
	check := &preflight{env: env, policy: policy, states: map[dshfs.FsTargetKey]*simulatedFile{}}
	refusals := []PatchRefusal{}
	for _, operation := range operations {
		failure, err := check.check(operation)
		if err != nil {
			return nil, err
		}
		if failure != nil {
			refusals = append(refusals, PatchRefusal{Operation: *operation.record, Failure: *failure})
		}
	}
	return refusals, nil
}
