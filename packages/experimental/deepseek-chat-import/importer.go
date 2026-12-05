// Port of DSH packages/experimental/deepseek-chat-import/src/importer.ts.
//
// Import of a complete DeepSeek chat export held in memory into a
// caller-chosen Workspace, one conversation at a time.
//
// `chat_session_index.json` selects the conversations to import. One streaming
// pass then stores the images of every chosen conversation and a second
// converts and writes each chosen conversation as its entry arrives. Nothing
// is inflated for a conversation the index did not choose.

package deepseekchatimport

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/session"
)

// manifestEntry is the archive entry naming the export format version.
const manifestEntry = "manifest.json"

// indexEntry is the archive entry listing every conversation with its order.
const indexEntry = "chat_session_index.json"

// conversationEntryPattern is a conversation file; the id is the entry name.
var conversationEntryPattern = regexp.MustCompile(`^chat_sessions/([^/]+)\.json$`)

// imageEntryPattern is an image file; the first path segment is the id of the
// conversation it belongs to.
var imageEntryPattern = regexp.MustCompile(`^chat_sessions/([^/]+)_files/[^/]+$`)

// imageFileIDPattern: a UUID file id starts every export image entry name,
// followed by `_`; older archives use `-` instead.
var imageFileIDPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}[_-]`)

var imageMediaTypes = map[string]attachment.ImageMediaType{
	".png":  attachment.MediaPNG,
	".jpg":  attachment.MediaJPEG,
	".jpeg": attachment.MediaJPEG,
	".webp": attachment.MediaWebP,
	".gif":  attachment.MediaGIF,
}

// SessionWriter is the part of a SessionHandle one import uses.
type SessionWriter interface {
	Append(ctx context.Context, events []session.SessionEvent) error
	Flush(ctx context.Context) error
	Close() error
}

// ImportPersistence is the durable store receiving each imported Session.
type ImportPersistence interface {
	Create(ctx context.Context, header session.SessionHeader) (SessionWriter, error)
}

// ImageStore is the optional image store; an AttachmentStore satisfies it.
type ImageStore interface {
	SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error)
}

// DeepseekChatImportDependencies are the services and inputs one import uses.
type DeepseekChatImportDependencies struct {
	// Persistence is the durable store receiving each imported Session.
	Persistence ImportPersistence
	// ProjectionCache is the optional Session-list projection cache refreshed
	// after each write (DSH `coldSnapshot(header, 0, events)`); nil when absent.
	ProjectionCache func(header session.SessionHeader, events []session.SessionEvent) error
	// Attachments is the optional image store; without it, exported images
	// become synthetic file cards.
	Attachments ImageStore
	// WorkspaceRegistered reports whether the target Workspace is still
	// registered; checked before each write.
	WorkspaceRegistered func(workspaceID string) bool
	// CreateID mints unique Session, message, and tool-call ids.
	CreateID func() string
	// Warn is the diagnostic for each conversation that was not imported and
	// each image left as a synthetic file card.
	Warn func(message string)
}

// DeepseekChatImportWorkspace is the Workspace receiving the imported
// Sessions; a registry Workspace satisfies it through WorkspaceOf.
type DeepseekChatImportWorkspace struct {
	// ID is the Workspace id reported in the result.
	ID string
	// Path is the canonical existing directory, used as every imported
	// Session's working directory.
	Path string
	// AttachSession records one stored Session as a member.
	AttachSession func(id session.SessionID) error
}

// ImportLimits are the deployment limits of one import (DSH importer.ts
// `DeepseekChatImportLimits`).
type ImportLimits struct {
	// MaxSessions is the maximum number of Sessions to write.
	MaxSessions int
	// MaxEntryBytes is the largest declared uncompressed size of one entry.
	MaxEntryBytes int64
	// MaxTitleBytes is the largest UTF-8 size of an imported title.
	MaxTitleBytes int
}

// DeepseekChatImportRequest is one import request.
type DeepseekChatImportRequest struct {
	// Archive is the complete export ZIP bytes.
	Archive []byte
	// Workspace receives the Sessions.
	Workspace DeepseekChatImportWorkspace
	// Limits are the Session count and size limits.
	Limits ImportLimits
	// OnProgress reports progress after the selection and after each
	// imported Session.
	OnProgress func(done, total int)
}

type rankedRow struct {
	id         string
	insertedAt int64
	updatedAt  int64
}

type storedImage struct {
	stored bool
	ref    attachment.ImageAttachmentRef
	reason string
}

type metadataReasons struct {
	missing DeepseekChatImportFailureReason
	damaged DeepseekChatImportFailureReason
}

// openArchive opens the export archive; tests wrap it to record by-name
// reads (DSH mocks `openExportArchive`).
var openArchive = OpenExportArchive

type importedSession struct {
	id   session.SessionID
	rank int
}

// ImportDeepseekChatExport imports the conversations selected by the export
// index into a Workspace.
//
// Failures detected before the passes (an unreadable archive, a missing or
// unreadable manifest or index, an oversized manifest or index entry, no
// conversation) write nothing; an archive whose structure breaks during a pass
// fails with `unreadable-archive` after the Sessions delivered before the break
// were written. One streaming pass stores the images of every chosen
// conversation before any conversation is parsed; a second converts each chosen
// conversation as its entry arrives and looks the stored references up. Each
// converted conversation is seed-validated before it is written; a
// conversation that fails is reported in `skipped`, the next older
// conversation the index lists takes its place, and the others continue.
//
// It fails with *ExportSourceError for an archive-level failure, or
// `workspace-not-found` when the Workspace is removed during the import, and
// with the cancellation cause of ctx; written Sessions remain.
func ImportDeepseekChatExport(ctx context.Context, deps DeepseekChatImportDependencies, request DeepseekChatImportRequest) (*DeepseekChatImportResult, error) {
	limits, workspace := request.Limits, request.Workspace
	archive, err := openArchive(ctx, request.Archive, limits.MaxEntryBytes)
	if err != nil {
		return nil, err
	}
	skipped := []DeepseekChatImportSkip{}
	report := func(item DeepseekChatImportSkip) {
		skipped = append(skipped, item)
		deps.Warn(fmt.Sprintf("deepseek-chat-import: conversation %s was not imported: %s", item.ConversationID, item.Reason))
	}

	manifest, err := readMetadata(ctx, archive, manifestEntry, metadataReasons{missing: ReasonMissingManifest, damaged: ReasonUnreadableArchive})
	if err != nil {
		return nil, err
	}
	// The version gates every later conversion, so it is checked before the index is read.
	manifestValue, _ := parseJSON(manifest)
	if version, ok := parseManifestVersion(manifestValue); !ok || version != SupportedExportFormatVersion {
		return nil, &ExportSourceError{
			Reason:  ReasonUnsupportedVersion,
			Message: fmt.Sprintf("manifest.json must declare export_format_version %d", SupportedExportFormatVersion),
		}
	}
	index, err := readMetadata(ctx, archive, indexEntry, metadataReasons{missing: ReasonMissingIndex, damaged: ReasonMissingIndex})
	if err != nil {
		return nil, err
	}
	ranked, err := parseIndex(index)
	if err != nil {
		return nil, err
	}
	total := min(limits.MaxSessions, len(ranked))
	chosen := make(map[string]int, total)
	chosenOrder := make([]string, 0, total)
	for rank, row := range ranked[:total] {
		chosen[row.id] = rank
		chosenOrder = append(chosenOrder, row.id)
	}
	request.OnProgress(0, total)

	options := ConvertConversationOptions{CreateID: deps.CreateID, MaxTitleBytes: limits.MaxTitleBytes}
	imported := []importedSession{}
	// handled are the chosen conversations whose archive entry was handled,
	// successfully or not.
	handled := map[string]bool{}
	// outstanding counts chosen conversations still owed a written Session
	// because an attempt failed.
	outstanding := 0
	// next is the rank of the next older conversation a failure may replace.
	next := total

	// A Workspace removed at any point stops the import before the next write.
	assertWorkspace := func() error {
		if !deps.WorkspaceRegistered(workspace.ID) || !isDirectory(workspace.Path) {
			return &ExportSourceError{
				Reason: ReasonWorkspaceNotFound, Message: fmt.Sprintf("workspace %s was removed during the import", workspace.ID),
			}
		}
		return nil
	}

	// The image pass runs before any conversation is parsed, so archive entry
	// order does not matter and the conversation pass only looks the references
	// up. An image whose conversation later fails stays stored without a
	// referencing event; attachment storage offers no removal. Checking the
	// Workspace first avoids storing images for a target that is already gone.
	if err := assertWorkspace(); err != nil {
		return nil, err
	}
	conversations := make(map[string]bool, len(chosen))
	for id := range chosen {
		conversations[id] = true
	}
	storedImages, err := storeImages(ctx, deps, archive, conversations)
	if err != nil {
		return nil, err
	}
	if err := cancelled(ctx); err != nil {
		return nil, err
	}

	// write writes one converted conversation; false when it was reported as
	// skipped.
	write := func(conversion *ConvertedConversation, rank int, conversationID string, title *string) (bool, error) {
		id, err := writeSession(ctx, deps, conversion, workspace.Path)
		if err == nil {
			err = attachSession(workspace, id)
		}
		if err != nil {
			if aborted := cancelled(ctx); aborted != nil {
				return false, aborted
			}
			report(DeepseekChatImportSkip{ConversationID: conversationID, Title: title, Reason: err.Error()})
			return false, nil
		}
		imported = append(imported, importedSession{id: id, rank: rank})
		request.OnProgress(len(imported), total)
		return true, nil
	}

	importConversation := func(conversationID string, data []byte) error {
		if err := assertWorkspace(); err != nil {
			return err
		}
		rank := chosen[conversationID]
		handled[conversationID] = true
		file, err := parseConversation(data)
		var conversion *ConvertedConversation
		if err == nil {
			conversion, err = convertWithStoredImages(deps, file, storedImages, options)
		}
		if err != nil {
			if aborted := cancelled(ctx); aborted != nil {
				return aborted
			}
			outstanding++
			report(DeepseekChatImportSkip{ConversationID: conversationID, Title: titleOf(file), Reason: err.Error()})
			return nil
		}
		written, err := write(conversion, rank, conversationID, file.Title)
		if err != nil {
			return err
		}
		if !written {
			outstanding++
		}
		return nil
	}

	handler := ExportStreamHandler{
		Select: func(entry ExportEntryInfo) bool {
			conversation, ok := conversationIDOf(entry.Name)
			if !ok {
				return false
			}
			_, isChosen := chosen[conversation]
			return isChosen
		},
		Reject: func(entry ExportEntryInfo, failure *ExportEntryError) {
			conversation, ok := conversationIDOf(entry.Name)
			if !ok {
				return
			}
			if _, isChosen := chosen[conversation]; !isChosen {
				return
			}
			handled[conversation] = true
			outstanding++
			report(DeepseekChatImportSkip{ConversationID: conversation, Title: nil, Reason: failure.Message})
		},
		Entry: func(entry ExportEntryInfo, data []byte) error {
			// Select admits only chosen conversation entries, whose names carry the id.
			conversation, _ := conversationIDOf(entry.Name)
			return importConversation(conversation, data)
		},
	}
	if err := archive.Stream(ctx, handler); err != nil {
		return nil, err
	}
	if err := cancelled(ctx); err != nil {
		return nil, err
	}

	// attemptRow reads one ranked conversation by name, collects the images it
	// references with one image pass, and writes it. This path serves the
	// conversations a failure pulled in after the conversation pass; Read
	// re-parses the central directory once for the conversation file.
	attemptRow := func(row rankedRow, rank int) (bool, error) {
		if err := assertWorkspace(); err != nil {
			return false, err
		}
		entry := conversationEntry(row.id)
		var file *ExportSessionFile
		var conversion *ConvertedConversation
		err := func() error {
			data, found, err := archive.Read(ctx, entry)
			if err != nil {
				return err
			}
			if !found {
				return &ExportEntryError{Message: entry + " is not in the export", Oversized: false}
			}
			if file, err = parseConversation(data); err != nil {
				return err
			}
			// The image pass shares this error path, so a missing parent or a
			// malformed fragment skips this conversation instead of the whole
			// import.
			plan, err := imagePlan(file)
			if err != nil {
				return err
			}
			images := map[string]storedImage{}
			if len(plan) > 0 {
				if images, err = storeImages(ctx, deps, archive, map[string]bool{row.id: true}); err != nil {
					return err
				}
			}
			conversion, err = convertWithStoredImages(deps, file, images, options)
			return err
		}()
		if err != nil {
			if aborted := cancelled(ctx); aborted != nil {
				return false, aborted
			}
			report(DeepseekChatImportSkip{ConversationID: row.id, Title: titleOf(file), Reason: err.Error()})
			return false, nil
		}
		return write(conversion, rank, row.id, file.Title)
	}

	// A chosen conversation the archive never carried: report it and let an
	// older conversation the index lists take its place.
	for _, conversationID := range chosenOrder {
		if handled[conversationID] {
			continue
		}
		outstanding++
		report(DeepseekChatImportSkip{ConversationID: conversationID, Title: nil, Reason: "the export has no file for this conversation"})
	}
	for outstanding > 0 && next < len(ranked) {
		row := ranked[next]
		next++
		written, err := attemptRow(row, next-1)
		if err != nil {
			return nil, err
		}
		if written {
			outstanding--
		}
	}
	sort.SliceStable(imported, func(left, right int) bool { return imported[left].rank < imported[right].rank })
	sessionIDs := make([]string, len(imported))
	for index, item := range imported {
		sessionIDs[index] = string(item.id)
	}
	return &DeepseekChatImportResult{
		WorkspaceID:       workspace.ID,
		WorkspacePath:     workspace.Path,
		SessionIDs:        sessionIDs,
		ConversationCount: len(ranked),
		OmittedByLimit:    len(ranked) - next,
		Skipped:           skipped,
	}, nil
}

func titleOf(file *ExportSessionFile) *string {
	if file == nil {
		return nil
	}
	return file.Title
}

// storeImages stores the images of the chosen conversations in one streaming
// pass, keyed by entry name. Only `chat_sessions/{id}_files/…` entries whose id
// is one of conversations are inflated, one at a time; a conversation entry is
// skipped. Each handled entry records either the stored reference or why it
// was not stored, so the conversation pass can warn with that reason.
func storeImages(ctx context.Context, deps DeepseekChatImportDependencies, archive ExportArchive, conversations map[string]bool) (map[string]storedImage, error) {
	stored := map[string]storedImage{}
	attachments := deps.Attachments
	if attachments == nil {
		return stored, nil
	}
	handler := ExportStreamHandler{
		Select: func(entry ExportEntryInfo) bool {
			conversation, ok := imageConversationIDOf(entry.Name)
			if !ok || !conversations[conversation] {
				return false
			}
			if _, ok := imageMediaTypeOf(entry.Name); ok {
				return true
			}
			// The entry is never inflated; the conversation pass reports the type
			// only if the selected branch references it.
			stored[entry.Name] = storedImage{reason: "unsupported image type"}
			return false
		},
		Reject: func(entry ExportEntryInfo, failure *ExportEntryError) {
			conversation, ok := imageConversationIDOf(entry.Name)
			if !ok || !conversations[conversation] {
				return
			}
			stored[entry.Name] = storedImage{reason: failure.Message}
		},
		Entry: func(entry ExportEntryInfo, data []byte) error {
			// Select admitted only an image entry whose extension it recognized.
			mediaType, _ := imageMediaTypeOf(entry.Name)
			name := imageNameOf(entry.Name)
			ref, err := attachments.SaveImage(attachment.SaveImageAttachment{Data: data, MediaType: mediaType, Name: &name})
			if err != nil {
				if aborted := cancelled(ctx); aborted != nil {
					return aborted
				}
				stored[entry.Name] = storedImage{reason: err.Error()}
				return nil
			}
			stored[entry.Name] = storedImage{stored: true, ref: ref}
			return nil
		},
	}
	if err := archive.Stream(ctx, handler); err != nil {
		return nil, err
	}
	return stored, nil
}

// convertWithStoredImages converts one conversation with the references the
// image pass stored. That pass runs before this conversion, so an image whose
// conversation later fails conversion or seed validation is already stored
// without a referencing event; neither SessionPersistence nor the attachment
// store offers a removal.
func convertWithStoredImages(deps DeepseekChatImportDependencies, file *ExportSessionFile, stored map[string]storedImage, options ConvertConversationOptions) (*ConvertedConversation, error) {
	if deps.Attachments == nil {
		return ConvertConversation(file, options)
	}
	plan, err := imagePlan(file)
	if err != nil {
		return nil, err
	}
	images := referencedImages(deps.Warn, plan, stored)
	if len(images) > 0 {
		options.Images = images
	}
	return ConvertConversation(file, options)
}

// readMetadata reads one metadata entry the import needs before the
// streaming pass. It fails with *ExportSourceError `too-large` for an
// oversized entry, and the given reason otherwise.
func readMetadata(ctx context.Context, archive ExportArchive, name string, reasons metadataReasons) ([]byte, error) {
	data, found, err := archive.Read(ctx, name)
	if err != nil {
		if aborted := cancelled(ctx); aborted != nil {
			return nil, aborted
		}
		// Apart from cancellation, Read fails only with an ExportEntryError.
		var entryError *ExportEntryError
		if !errors.As(err, &entryError) {
			return nil, err
		}
		reason := reasons.damaged
		if entryError.Oversized {
			reason = ReasonTooLarge
		}
		return nil, &ExportSourceError{Reason: reason, Message: entryError.Message, Cause: err}
	}
	if !found {
		return nil, &ExportSourceError{Reason: reasons.missing, Message: "the archive has no " + name}
	}
	return data, nil
}

// parseIndex ranks the conversations the index lists, most recently updated
// first. It fails with `missing-index` when the entry is not a conversation
// index and `no-conversations` when it lists none.
func parseIndex(data []byte) ([]rankedRow, error) {
	value, _ := parseJSON(data)
	parsed, ok := parseSessionIndex(value)
	if !ok {
		return nil, &ExportSourceError{Reason: ReasonMissingIndex, Message: "the archive has no readable chat_session_index.json"}
	}
	seen := map[string]bool{}
	rows := []rankedRow{}
	for _, row := range parsed {
		if seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		rows = append(rows, rankedRow{id: row.ID, insertedAt: row.InsertedAt, updatedAt: row.UpdatedAt})
	}
	if len(rows) == 0 {
		return nil, &ExportSourceError{Reason: ReasonNoConversations, Message: "the export contains no importable conversation"}
	}
	sort.SliceStable(rows, func(left, right int) bool { return compareRanks(rows[left], rows[right]) < 0 })
	return rows, nil
}

// compareRanks orders two index rows: most recently updated first, then most
// recently inserted, then by id.
func compareRanks(left, right rankedRow) int {
	if left.updatedAt != right.updatedAt {
		if right.updatedAt > left.updatedAt {
			return 1
		}
		return -1
	}
	if left.insertedAt != right.insertedAt {
		if right.insertedAt > left.insertedAt {
			return 1
		}
		return -1
	}
	if lessUTF16(left.id, right.id) {
		return -1
	}
	return 1
}

// lessUTF16 is JavaScript's `<` on strings: UTF-16 code unit order.
func lessUTF16(left, right string) bool {
	a, b := utf16.Encode([]rune(left)), utf16.Encode([]rune(right))
	for index := 0; index < len(a) && index < len(b); index++ {
		if a[index] != b[index] {
			return a[index] < b[index]
		}
	}
	return len(a) < len(b)
}

func conversationIDOf(name string) (string, bool) {
	match := conversationEntryPattern.FindStringSubmatch(name)
	if match == nil {
		return "", false
	}
	return match[1], true
}

func imageConversationIDOf(name string) (string, bool) {
	match := imageEntryPattern.FindStringSubmatch(name)
	if match == nil {
		return "", false
	}
	return match[1], true
}

func imageMediaTypeOf(name string) (attachment.ImageMediaType, bool) {
	mediaType, ok := imageMediaTypes[strings.ToLower(nodeExtname(name))]
	return mediaType, ok
}

// nodeExtname is Node's `path.extname`: the extension of the last path
// segment from its last `.`; empty when the segment has no `.`, starts with
// its only leading run of dots, or is `..`. Windows also splits on `\`.
func nodeExtname(name string) string {
	separators := "/"
	if runtime.GOOS == "windows" {
		separators = "/\\"
	}
	trimmed := strings.TrimRight(name, separators)
	base := trimmed[strings.LastIndexAny(trimmed, separators)+1:]
	dot := strings.LastIndex(base, ".")
	if dot <= 0 || base == ".." {
		return ""
	}
	return base[dot:]
}

// imageNameOf is the display name of one image entry: its leaf name without
// the leading file id. The export names the entry `{file_id}_{file_name}`, so
// the rest is the original file name even when it contains underscores.
func imageNameOf(name string) string {
	leaf := name[strings.LastIndex(name, "/")+1:]
	return imageFileIDPattern.ReplaceAllString(leaf, "")
}

func conversationEntry(id string) string { return "chat_sessions/" + id + ".json" }

// parseConversation validates one conversation file's bytes; it fails naming
// the JSON or schema defect.
func parseConversation(data []byte) (*ExportSessionFile, error) {
	value, ok := parseJSON(data)
	if !ok {
		return nil, errors.New("invalid conversation file: not valid JSON")
	}
	file, issues := parseSessionFile(value)
	if file == nil {
		return nil, errors.New("invalid conversation file: " + strings.Join(issues, "; "))
	}
	return file, nil
}

type plannedImage struct {
	exportPath string
	fileID     string
}

// imagePlan plans the images of the imported branch by `export_path`, in
// first-seen order with later duplicates replacing the file id (a JS Map).
func imagePlan(file *ExportSessionFile) ([]plannedImage, error) {
	chain, err := SelectBranch(file)
	if err != nil {
		return nil, err
	}
	plan := []plannedImage{}
	positions := map[string]int{}
	for _, message := range chain {
		if message.Role != "USER" {
			continue
		}
		for _, envelope := range message.Fragments {
			fragment, err := ParseKnownFragment(envelope)
			if err != nil {
				return nil, err
			}
			if fragment == nil || fragment.Type != "FILE" {
				continue
			}
			for _, entry := range fragment.Files {
				if !entry.IsImage || entry.ExportPath == nil {
					continue
				}
				if position, ok := positions[*entry.ExportPath]; ok {
					plan[position].fileID = entry.ID
					continue
				}
				positions[*entry.ExportPath] = len(plan)
				plan = append(plan, plannedImage{exportPath: *entry.ExportPath, fileID: entry.ID})
			}
		}
	}
	return plan, nil
}

// referencedImages maps the images of one conversation to the references the
// image pass stored. An entry the pass did not handle or could not store
// becomes a synthetic file card with one warning naming the reason.
func referencedImages(warn func(string), plan []plannedImage, stored map[string]storedImage) map[string]attachment.ImageAttachmentRef {
	images := map[string]attachment.ImageAttachmentRef{}
	for _, planned := range plan {
		outcome, ok := stored[planned.exportPath]
		if !ok {
			warn(fmt.Sprintf("deepseek-chat-import: image %s is not stored: not in the export", planned.exportPath))
			continue
		}
		if !outcome.stored {
			warn(fmt.Sprintf("deepseek-chat-import: image %s is not stored: %s", planned.exportPath, outcome.reason))
			continue
		}
		images[planned.fileID] = outcome.ref
	}
	return images
}

// attachSession records one stored Session as a Workspace member, naming the
// stored id when that fails.
func attachSession(workspace DeepseekChatImportWorkspace, id session.SessionID) error {
	if err := workspace.AttachSession(id); err != nil {
		// SessionPersistence offers no removal, so the stored Session stays outside the Workspace.
		return &wrappedError{message: fmt.Sprintf("stored as Session %s but not added to the workspace: %s", id, err.Error()), cause: err}
	}
	return nil
}

// wrappedError is DSH `new Error(message, {cause})`.
type wrappedError struct {
	message string
	cause   error
}

func (e *wrappedError) Error() string { return e.message }

func (e *wrappedError) Unwrap() error { return e.cause }

func writeSession(ctx context.Context, deps DeepseekChatImportDependencies, conversion *ConvertedConversation, cwd string) (session.SessionID, error) {
	id := session.SessionID(deps.CreateID())
	header := session.SessionHeader{Version: session.SessionFormatVersion, ID: id, CreatedAt: conversion.CreatedAt, Cwd: cwd, IsSeeded: false}
	// Run the seed validation of a live Session before storing the log.
	if err := session.ValidateSessionLog(header, conversion.Events, session.ValidateSessionLogOptions{HasEvents: true}); err != nil {
		return "", err
	}
	if err := cancelled(ctx); err != nil {
		return "", err
	}
	handle, err := deps.Persistence.Create(ctx, header)
	if err != nil {
		return "", err
	}
	err = handle.Append(ctx, conversion.Events)
	if err == nil {
		err = handle.Flush(ctx)
	}
	if closeErr := handle.Close(); closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	if deps.ProjectionCache != nil {
		if err := deps.ProjectionCache(header, conversion.Events); err != nil {
			return "", err
		}
	}
	return id, nil
}

// isDirectory treats a path that cannot be read like a removed directory.
func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
