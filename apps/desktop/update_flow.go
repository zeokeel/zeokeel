// Port of the coordinator half of DSH apps/desktop/src/update-coordinator.ts:
// one check, one download, one install decision, with the questions and the
// outcome handed back to the shell.
//
// DSH shows a download button, verifies in the updater, stops active tasks
// before installation (updateActiveTasks / updateStopTasks), then hands the
// staged file to electron-updater. This file keeps that sequence and those
// strings, but every side effect is a seam: the check and download go through
// UpdateOptions/DownloadOptions, installation goes through InstallExecution,
// and the user's answers come from Confirm. A test can therefore drive the whole
// flow against httptest servers and a fake installer without touching a network
// or an installed application.

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
)

// UpdatePromptKind names one question in the update flow.
type UpdatePromptKind string

// The questions the flow asks, in order.
const (
	// PromptDownload asks whether to download the new version.
	PromptDownload UpdatePromptKind = "download"
	// PromptStopTasks asks whether to interrupt running work.
	PromptStopTasks UpdatePromptKind = "stop-tasks"
	// PromptInstall asks whether to install the downloaded version.
	PromptInstall UpdatePromptKind = "install"
)

// UpdatePrompt is one question the shell renders as a native dialog.
type UpdatePrompt struct {
	// Kind identifies the question.
	Kind UpdatePromptKind
	// Title and Body are the dialog text.
	Title string
	Body  string
	// ConfirmLabel and CancelLabel are the buttons.
	ConfirmLabel string
	CancelLabel  string
}

// UpdateStage names a progress point the shell may surface.
type UpdateStage string

// Progress points.
const (
	// StageChecking is the release query.
	StageChecking UpdateStage = "checking"
	// StageDownloading is the asset transfer and verification.
	StageDownloading UpdateStage = "downloading"
	// StageInstalling is the install step.
	StageInstalling UpdateStage = "installing"
)

// UpdateTaskReport is what installing now would interrupt.
type UpdateTaskReport struct {
	// Active reports a running conversation, queued message, or live job.
	Active bool
	// Scheduled reports an armed reminder in a loaded session.
	Scheduled bool
}

// Interrupts reports whether installing now would stop work.
func (r UpdateTaskReport) Interrupts() bool { return r.Active || r.Scheduled }

// UpdateFlowOptions are the collaborators of one update run.
type UpdateFlowOptions struct {
	// Messages supplies the user-facing strings.
	Messages Messages
	// Update are the check options (client, API root, current version, platform).
	Update UpdateOptions
	// FS is the file system seam; nil uses the real one.
	FS ShellFileSystem
	// Run runs the installer command; nil uses RunExternalCommand.
	Run CommandRunner
	// Open hands a path to the desktop; nil refuses manual steps.
	Open func(path string) error
	// Dir is the download staging directory; empty uses DefaultUpdateDir.
	Dir string
	// ExePath is the running executable (replace strategy); empty means
	// os.Executable().
	ExePath string
	// MaxBytes bounds the download; 0 means DefaultUpdateMaxBytes.
	MaxBytes int64
	// Confirm asks one question; nil answers no.
	Confirm func(ctx context.Context, prompt UpdatePrompt) bool
	// InspectTasks reports running work; nil means "nothing is running".
	InspectTasks func(ctx context.Context) (UpdateTaskReport, error)
	// Status observes progress; nil is silent.
	Status func(stage UpdateStage, check UpdateCheck)
	// Helper stages a platform installer that has to run after this process
	// exits (AppImage replace, dmg swap, silent NSIS run). Nil keeps the
	// in-process behaviour: the caller installs the download itself.
	Helper func(step InstallStep) error
}

// UpdateOutcome is what one update run did.
type UpdateOutcome struct {
	// Check is the classified release.
	Check UpdateCheck
	// Download is the verified file, when one was fetched.
	Download DownloadResult
	// Step is the planned installation.
	Step InstallStep
	// Installed reports that ExecuteInstall completed.
	Installed bool
	// Downloaded reports that a verified file is on disk.
	Downloaded bool
	// Deferred reports that the user declined a question; nothing failed.
	Deferred bool
	// Manual reports that the user has to finish the installation.
	Manual bool
	// Note is the sentence the shell shows after the run.
	Note string
}

// RunUpdate performs the whole update: check, consent, download, verify,
// consent, install. A nil error with Deferred set means the user chose to wait.
func RunUpdate(ctx context.Context, options UpdateFlowOptions) (UpdateOutcome, error) {
	messages := options.Messages
	if messages.UpdateTitle == "" {
		// A caller that forgot the catalog still gets usable questions rather
		// than dialogs with empty buttons.
		messages = DefaultMessages
	}
	status := func(stage UpdateStage, check UpdateCheck) {
		if options.Status != nil {
			options.Status(stage, check)
		}
	}
	status(StageChecking, UpdateCheck{})
	check, err := CheckForUpdate(ctx, options.Update)
	if err != nil {
		return UpdateOutcome{}, err
	}
	outcome := UpdateOutcome{Check: check}
	if !check.Available {
		return outcome, nil
	}
	if check.AssetURL == "" {
		return outcome, ErrNoUpdateAsset
	}
	if !askUpdate(options.Confirm, ctx, UpdateDownloadPrompt(messages, check)) {
		outcome.Deferred = true
		return outcome, nil
	}

	status(StageDownloading, check)
	download, err := DownloadUpdate(ctx, DownloadOptions{
		Check:     check,
		Client:    options.Update.Client,
		FS:        options.FS,
		Dir:       options.Dir,
		MaxBytes:  options.MaxBytes,
		UserAgent: options.Update.UserAgent,
	})
	if err != nil {
		return outcome, err
	}
	outcome.Download = download
	outcome.Downloaded = true

	exePath := options.ExePath
	if exePath == "" {
		exePath, _ = os.Executable()
	}
	step, err := PlanInstall(InstallOptions{
		GOOS:      options.Update.GOOS,
		ExePath:   exePath,
		AssetName: download.AssetName,
		AssetPath: download.Path,
	})
	if err != nil {
		return outcome, err
	}
	outcome.Step = step
	if step.Kind == InstallManual || step.Kind == InstallUnsupported {
		outcome.Manual = true
		outcome.Note = fmt.Sprintf("%s\n\n%s", step.Detail, download.Path)
		if step.Kind == InstallManual && options.Open != nil && step.OpenPath != "" {
			if err := options.Open(step.OpenPath); err != nil {
				// Opening is a convenience; the download is still usable, so
				// report it as a note instead of failing the update.
				outcome.Note += "\n\n" + err.Error()
			}
		}
		return outcome, nil
	}

	// Installing stops whatever is running: ask first, exactly as DSH does
	// before it takes the restart lock.
	if options.InspectTasks != nil {
		report, inspectErr := options.InspectTasks(ctx)
		if inspectErr != nil {
			return outcome, fmt.Errorf("desktop update: inspect tasks: %w", inspectErr)
		}
		if report.Interrupts() && !askUpdate(options.Confirm, ctx, UpdateStopTasksPrompt(messages)) {
			outcome.Deferred = true
			outcome.Note = fmt.Sprintf("%s\n\n%s", messages.UpdateLaterNote, download.Path)
			return outcome, nil
		}
	}
	if !askUpdate(options.Confirm, ctx, UpdateInstallPrompt(messages, check, step)) {
		outcome.Deferred = true
		outcome.Note = fmt.Sprintf("%s\n\n%s", messages.UpdateLaterNote, download.Path)
		return outcome, nil
	}

	status(StageInstalling, check)
	if options.Helper != nil {
		// The download installs itself when this process exits: the running image
		// is never the file being overwritten, and the next start is the new
		// version.
		if err := options.Helper(step); err != nil {
			return outcome, err
		}
		outcome.Installed = true
		outcome.Note = messages.UpdateRestartNote
		return outcome, nil
	}
	if err := ExecuteInstall(ctx, step, InstallExecution{
		FS:   options.FS,
		Run:  options.Run,
		Open: options.Open,
	}); err != nil {
		return outcome, err
	}
	outcome.Installed = true
	if step.RestartRequired {
		outcome.Note = messages.UpdateRestartNote
	}
	return outcome, nil
}

// askUpdate asks one question; a missing Confirmer answers no.
func askUpdate(confirm func(context.Context, UpdatePrompt) bool, ctx context.Context, prompt UpdatePrompt) bool {
	if confirm == nil {
		return false
	}
	return confirm(ctx, prompt)
}

// UpdateDownloadPrompt is the "a new version is available" question.
func UpdateDownloadPrompt(messages Messages, check UpdateCheck) UpdatePrompt {
	body := FillUpdateTemplate(messages.UpdateAvailableLine, "version", check.Latest)
	body += "\n\n" + messages.UpdateDetail
	if check.AssetName != "" {
		body += "\n\n" + FillUpdateTemplate(messages.UpdateAssetLine, "asset", check.AssetName)
	}
	return UpdatePrompt{
		Kind:         PromptDownload,
		Title:        messages.UpdateTitle,
		Body:         body,
		ConfirmLabel: messages.UpdateDownload,
		CancelLabel:  messages.UpdateLater,
	}
}

// UpdateStopTasksPrompt is the "installing stops the running tasks" question.
func UpdateStopTasksPrompt(messages Messages) UpdatePrompt {
	return UpdatePrompt{
		Kind:         PromptStopTasks,
		Title:        messages.UpdateActiveTasks,
		Body:         messages.UpdateActiveTasksDetail,
		ConfirmLabel: messages.UpdateStopTasks,
		CancelLabel:  messages.UpdateLater,
	}
}

// UpdateInstallPrompt is the "install the downloaded version" question.
func UpdateInstallPrompt(messages Messages, check UpdateCheck, step InstallStep) UpdatePrompt {
	body := FillUpdateTemplate(messages.UpdateReadyLine, "version", check.Latest)
	if step.Detail != "" {
		body += "\n\n" + step.Detail
	}
	body += "\n\n" + messages.UpdateReadyDetail
	return UpdatePrompt{
		Kind:         PromptInstall,
		Title:        messages.UpdateTitle,
		Body:         body,
		ConfirmLabel: messages.UpdateInstall,
		CancelLabel:  messages.UpdateLater,
	}
}

// FillUpdateTemplate replaces `{key}` placeholders in one shell string. The
// shell's strings keep DSH's `{version}` spelling so the English wording is
// unchanged from the reference.
func FillUpdateTemplate(template, key, value string) string {
	return strings.ReplaceAll(template, "{"+key+"}", value)
}

// isUpdateSourceGap reports the conditions where the release itself cannot be
// installed here (no release, no matching asset). The shell answers those with
// the release page instead of an error dialog; a bad download or a failed
// checksum stays an error, because retrying is the right next step.
func isUpdateSourceGap(err error) bool {
	return errors.Is(err, ErrNoUpdateAsset) || errors.Is(err, ErrNoUpdateSource)
}
