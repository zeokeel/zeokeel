// Port of DSH packages/fs/tool-fs/src/patch/plan.ts.
//
// Patch parsing and target identity shared by preflight and sequential
// commits.

package toolfs

import (
	"context"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

// patchEnv bundles what the executor stages share.
type patchEnv struct {
	ctx     cordis.Context
	fs      dshfs.FileSystem
	sandbox *FsSandboxController
	exec    *tools.ToolExecution
}

// planPatch resolves every operation without dropping repeated aliases or
// splitting moves. A parse failure returns the *fspatch.PatchParseError.
func planPatch(env patchEnv, request PatchExecutionRequest) (*patchPlan, error) {
	parsed, err := fspatch.ParsePatch(request.Patch)
	if err != nil {
		return nil, err
	}
	targets := map[dshfs.FsTargetKey]dshfs.FsTarget{}
	resolve := func(path string) (dshfs.FsTarget, error) {
		options, err := sessionResolveOptions(env.ctx, env.exec)
		if err != nil {
			return dshfs.FsTarget{}, err
		}
		target, err := env.fs.Resolve(env.exec.Signal, path, options)
		if err != nil {
			return dshfs.FsTarget{}, err
		}
		if prior, ok := targets[target.TargetKey]; ok {
			return prior, nil
		}
		targets[target.TargetKey] = target
		return target, nil
	}
	result := &patchPlan{operations: []*plannedOperation{}, refusals: []PatchRefusal{}}
	for index, operation := range parsed {
		record := &PatchOperationRecord{Index: index, Kind: operation.Kind, Path: operation.Path, PatchLine: operation.LineNumber}
		if operation.Kind == fspatch.KindUpdate && operation.MoveTo != nil {
			record.Kind = "move"
			record.Destination = *operation.MoveTo
		}
		failurePath := operation.Path
		err := func() error {
			target, err := resolve(operation.Path)
			if err != nil {
				return err
			}
			record.Path = target.DisplayPath
			planned := &plannedOperation{record: record, target: target, rawPath: operation.Path, kind: operation.Kind}
			switch operation.Kind {
			case fspatch.KindAdd:
				planned.content = operation.Content
			case fspatch.KindUpdate:
				planned.hunks = operation.Hunks
				if operation.MoveTo != nil {
					failurePath = *operation.MoveTo
					destination, err := resolve(*operation.MoveTo)
					if err != nil {
						return err
					}
					record.Destination = destination.DisplayPath
					planned.kind = "move"
					planned.destination = destination
				}
			}
			result.operations = append(result.operations, planned)
			return nil
		}()
		if err != nil {
			fsErr, ok := asFsError(err)
			if !ok {
				return nil, err
			}
			result.refusals = append(result.refusals, PatchRefusal{Operation: *record, Failure: patchFailure(env.sandbox, request.SandboxPolicy, fsErr, failurePath)})
		}
	}
	return result, nil
}

// sourceIntent obtains a source guard without recording an observation.
func sourceIntent(c context.Context, ctx cordis.Context, exec *tools.ToolExecution, target dshfs.FsTarget, kind string) (*dshfs.FsVersion, error) {
	if kind == "delete" {
		return dshfs.DeleteIntent(c, ctx, target, exec)
	}
	return dshfs.EditIntent(c, ctx, target, exec)
}

// destinationIntent obtains a write guard without recording an observation.
func destinationIntent(c context.Context, ctx cordis.Context, exec *tools.ToolExecution, target dshfs.FsTarget) (*dshfs.FsWriteIntent, error) {
	return dshfs.WriteIntent(c, ctx, target, exec)
}

// patchFailure preserves filesystem codes while applying the existing
// model-facing error policy.
func patchFailure(controller *FsSandboxController, policy *sandbox.SandboxExecutionPolicy, err *dshfs.FsError, path string) PatchFailure {
	mapped, _ := asFsError(RemediateFsError(controller.MapError(err, policy), path))
	return PatchFailure{Code: mapped.Code, Message: mapped.Message}
}

// mutationTargets lists all targets the operation can mutate, destination
// first for a move.
func mutationTargets(operation *plannedOperation) []dshfs.FsTarget {
	if operation.kind == "move" {
		return []dshfs.FsTarget{operation.destination, operation.target}
	}
	return []dshfs.FsTarget{operation.target}
}

// hunkValues copies parsed hunks into the provider's value slice.
func hunkValues(hunks []*fspatch.PatchHunk) []fspatch.PatchHunk {
	out := make([]fspatch.PatchHunk, len(hunks))
	for i, hunk := range hunks {
		out[i] = *hunk
	}
	return out
}
