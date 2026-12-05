// Port of DSH packages/fs/tool-fs/src/patch/execute.ts and
// src/patch/index.ts.
//
// Sequential provider commits with truthful partial results and uncertainty
// checks, behind the preflighting executor entry point.

package toolfs

import (
	"context"
	"errors"
	"sort"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	fspatch "github.com/zeokeel/zeokeel/packages/fs/fs-patch"
	"github.com/zeokeel/zeokeel/packages/sandbox/sandbox"
)

type beforeTarget struct {
	target dshfs.FsTarget
	info   *dshfs.FsInfo
}

func unchanged(env patchEnv, before []beforeTarget) (bool, error) {
	for _, entry := range before {
		// An aborted tool signal must not cancel the independent outcome check.
		after, err := env.fs.Stat(context.Background(), entry.target)
		if err != nil {
			if _, ok := asFsError(err); ok {
				return false, nil
			}
			return false, err
		}
		afterVersion, afterOK := infoVersion(after)
		beforeVersion, beforeOK := infoVersion(entry.info)
		if afterOK != beforeOK || afterVersion != beforeVersion {
			return false, nil
		}
	}
	return true, nil
}

func strp(value string) *string { return &value }

// commitPatch commits a fully admitted plan; the first failure stops later
// operations without rollback.
func commitPatch(env patchEnv, policy *sandbox.SandboxExecutionPolicy, operations []*plannedOperation) (PatchExecutionReport, error) {
	ctx, fs, exec := env.ctx, env.fs, env.exec
	signal := exec.Signal
	outcomes := make([]PatchOperationOutcome, len(operations))
	for i, operation := range operations {
		outcomes[i] = PatchOperationOutcome{Status: StatusSkipped, Operation: *operation.record}
	}
	cancelled := false
	for index, operation := range operations {
		if signal.Err() != nil {
			cancelled = true
			break
		}
		started := false
		before := []beforeTarget{}
		failurePath := operation.target.DisplayPath
		target := operation.target
		record := *operation.record
		var outcome PatchOperationOutcome
		err := func() error {
			for _, mutated := range mutationTargets(operation) {
				info, err := fs.Stat(signal, mutated)
				if err != nil {
					return err
				}
				before = append(before, beforeTarget{target: mutated, info: info})
			}
			switch operation.kind {
			case "add":
				intent, err := destinationIntent(signal, ctx, exec, target)
				if err != nil {
					return err
				}
				started = true
				result, err := fs.WriteText(signal, target, operation.content, intent, policy)
				if err != nil {
					return err
				}
				dshfs.EmitObserved(ctx, target, dshfs.FsObservation{Kind: "present", Version: result.Version}, exec)
				outcome = PatchOperationOutcome{Status: StatusCompleted, Operation: record, Changes: []PatchFileChange{{Path: fs.ProcessPath(target), Before: result.Before, After: strp(result.After)}}}
			case fspatch.KindUpdate:
				intent, err := sourceIntent(signal, ctx, exec, target, "edit")
				if err != nil {
					return err
				}
				started = true
				result, err := fs.PatchText(signal, target, hunkValues(operation.hunks), intent, policy)
				if err != nil {
					return err
				}
				dshfs.EmitObserved(ctx, target, dshfs.FsObservation{Kind: "present", Version: result.Version}, exec)
				outcome = PatchOperationOutcome{Status: StatusCompleted, Operation: record, Changes: []PatchFileChange{{Path: fs.ProcessPath(target), Before: strp(result.Before), After: strp(result.After)}}}
			case "delete":
				intent, err := sourceIntent(signal, ctx, exec, target, "delete")
				if err != nil {
					return err
				}
				started = true
				result, err := fs.DeleteFile(signal, target, intent, policy)
				if err != nil {
					return err
				}
				dshfs.EmitObserved(ctx, target, dshfs.FsObservation{Kind: "absent"}, exec)
				outcome = PatchOperationOutcome{Status: StatusCompleted, Operation: record, Changes: []PatchFileChange{{Path: fs.ProcessPath(target), Before: result.Before, After: nil}}}
			case "move":
				expectedSource, err := sourceIntent(signal, ctx, exec, target, "edit")
				if err != nil {
					return err
				}
				failurePath = operation.destination.DisplayPath
				expectedDestination, err := destinationIntent(signal, ctx, exec, operation.destination)
				if err != nil {
					return err
				}
				started = true
				result, err := fs.MoveFile(signal, target, operation.destination, dshfs.MoveOptions{
					Hunks: hunkValues(operation.hunks), ExpectedSource: expectedSource, ExpectedDestination: expectedDestination,
				}, policy)
				if err != nil {
					return err
				}
				changes := []PatchFileChange{{Path: fs.ProcessPath(operation.destination), Before: result.Destination.Before, After: strp(result.Destination.After)}}
				dshfs.EmitObserved(ctx, operation.destination, dshfs.FsObservation{Kind: "present", Version: result.Destination.Version}, exec)
				if result.SourceDeleted {
					dshfs.EmitObserved(ctx, target, dshfs.FsObservation{Kind: "absent"}, exec)
					changes = append(changes, PatchFileChange{Path: fs.ProcessPath(target), Before: result.SourceBefore, After: nil})
					outcome = PatchOperationOutcome{Status: StatusCompleted, Operation: record, Changes: changes}
				} else {
					failure := dshfs.NewFsError(result.SourceFailure.Message, result.SourceFailure.Code, nil)
					mapped := patchFailure(env.sandbox, policy, failure, target.DisplayPath)
					outcome = PatchOperationOutcome{Status: StatusFailed, Operation: record, Failure: &mapped, Changes: changes}
				}
			}
			return nil
		}()
		if err != nil {
			fsErr, ok := asFsError(err)
			if !ok {
				return PatchExecutionReport{}, err
			}
			failure := patchFailure(env.sandbox, policy, fsErr, failurePath)
			uncertain := false
			if started {
				switch fsErr.Code {
				case "FS_ABORTED":
					uncertain = true
				case "FS_IO_ERROR":
					same, err := unchanged(env, before)
					if err != nil {
						return PatchExecutionReport{}, err
					}
					uncertain = !same
				}
			}
			if uncertain {
				failure.Message += " — re-read the affected files before retrying"
				outcome = PatchOperationOutcome{Status: StatusUnknown, Operation: record, Failure: &failure}
			} else {
				outcome = PatchOperationOutcome{Status: StatusFailed, Operation: record, Failure: &failure, Changes: []PatchFileChange{}}
			}
		}
		outcomes[index] = outcome
		if outcome.Status != StatusCompleted {
			cancelled = signal.Err() != nil
			break
		}
	}
	affectedPaths := []string{}
	seen := map[string]bool{}
	for _, outcome := range outcomes {
		for _, change := range outcome.Changes {
			if !seen[change.Path] {
				seen[change.Path] = true
				affectedPaths = append(affectedPaths, change.Path)
			}
		}
	}
	return PatchExecutionReport{Phase: PhaseCommit, Outcomes: outcomes, AffectedPaths: affectedPaths, Cancelled: cancelled}, nil
}

// ExecutePatch preflights a whole patch before sequential guarded
// mutations; business failures become records. An error return is an
// unexpected defect.
func (c *FsSandboxController) executePatch(env patchEnv, request PatchExecutionRequest) (PatchExecutionReport, error) {
	plan, err := planPatch(env, request)
	if err != nil {
		var parseErr *fspatch.PatchParseError
		if !errors.As(err, &parseErr) {
			return PatchExecutionReport{}, err
		}
		return PatchExecutionReport{Phase: PhaseSyntax, Failure: &PatchFailure{Code: "PATCH_SYNTAX", Message: parseErr.Error()}}, nil
	}
	preflightRefusals, err := preflightPatch(env, request.SandboxPolicy, plan.operations)
	if err != nil {
		return PatchExecutionReport{}, err
	}
	refusals := append(append([]PatchRefusal{}, plan.refusals...), preflightRefusals...)
	sort.SliceStable(refusals, func(i, j int) bool { return refusals[i].Operation.Index < refusals[j].Operation.Index })
	if len(refusals) > 0 {
		return PatchExecutionReport{Phase: PhasePreflight, Refusals: refusals}, nil
	}
	return commitPatch(env, request.SandboxPolicy, plan.operations)
}
