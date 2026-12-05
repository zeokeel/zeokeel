// Port of DSH packages/llm/llm-deepseek/src/request-files.ts.
//
// Shared Files resolution, bounded stale-id recovery, and normalized-image
// diagnostics.

package llmdeepseek

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/util/timeout"
)

// ImageWireLocation is the position of an image occurrence in the request's
// conversation messages.
type ImageWireLocation struct {
	Message int
	Image   int
}

// FileResolutionFailure is a file upload failure eligible for request-wide
// inline fallback.
type FileResolutionFailure struct{ Cause error }

func (e *FileResolutionFailure) Error() string {
	return "DeepSeek Files API could not resolve a request image."
}

// Unwrap returns the upload failure.
func (e *FileResolutionFailure) Unwrap() error { return e.Cause }

// ErrorName is the JavaScript error name.
func (e *FileResolutionFailure) ErrorName() string { return "FileResolutionFailure" }

var (
	reasonBeforeImage = regexp.MustCompile(`(?i)(?:unsupported|invalid|cannot read|failed to (?:decode|process)).{0,40}image`)
	imageBeforeReason = regexp.MustCompile(`(?i)image.{0,40}(?:unsupported|invalid|cannot be decoded)`)
	fileMention       = regexp.MustCompile(`(?i)\bfile(?:[_ -]?(?:id|api|not[_ -]?found|deleted|expired))?`)
	fileMissing       = regexp.MustCompile(`(?i)(?:expired|not[_ -]?found|deleted|do(?:es)? not exist|not created under (?:this|your) account)`)
	fileInvalidID     = regexp.MustCompile(`(?i)(?:invalid.{0,20}file[_ -]?(?:id|api)|file[_ -]?(?:id|api).{0,20}invalid)`)
)

func providerRejectedNormalizedImage(detail string) bool {
	return reasonBeforeImage.MatchString(detail) || imageBeforeReason.MatchString(detail)
}

type usedRequestFile struct {
	version  llm.RequestImageAttachment
	fileID   DeepSeekFileID
	location ImageWireLocation
}

func providerRejectedFileID(detail string) bool {
	return fileMention.MatchString(detail) && (fileMissing.MatchString(detail) || fileInvalidID.MatchString(detail))
}

func identifierRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '-'
}

func detailNamesFileID(detail string, fileID DeepSeekFileID) bool {
	id := string(fileID)
	if id == "" {
		return false
	}
	offset := 0
	for {
		index := strings.Index(detail[offset:], id)
		if index < 0 {
			return false
		}
		start := offset + index
		end := start + len(id)
		before, _ := utf8.DecodeLastRuneInString(detail[:start])
		after, _ := utf8.DecodeRuneInString(detail[end:])
		if (start == 0 || !identifierRune(before)) && (end == len(detail) || !identifierRune(after)) {
			return true
		}
		offset = start + 1
	}
}

func staleMappings(files []usedRequestFile, detail string) []usedRequestFile {
	seen := map[string]int{}
	unique := []usedRequestFile{}
	for _, file := range files {
		key := string(file.version.VariantID) + "\x00" + string(file.fileID)
		if at, ok := seen[key]; ok {
			unique[at] = file
			continue
		}
		seen[key] = len(unique)
		unique = append(unique, file)
	}
	exact := []usedRequestFile{}
	for _, file := range unique {
		if detailNamesFileID(detail, file.fileID) {
			exact = append(exact, file)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return unique
}

func normalizedImageFacts(file usedRequestFile) string {
	version := file.version
	name := string(version.Attachment.AttachmentID)
	if version.Attachment.Name != nil {
		name = *version.Attachment.Name
	}
	colour := "sRGB"
	if version.HasAlpha {
		colour = "sRGBA"
	}
	return fmt.Sprintf(`"%s" at message %d, image %d `, name, file.location.Message, file.location.Image) +
		fmt.Sprintf("(%s, 8-bit %s, %dx%d)", version.MediaType, colour, version.Width, version.Height)
}

func normalizedImageDiagnostic(files []usedRequestFile, providerMessage, providerDetail string) string {
	var target *usedRequestFile
	for i := range files {
		if detailNamesFileID(providerDetail, files[i].fileID) {
			target = &files[i]
			break
		}
	}
	if target == nil && len(files) == 1 {
		target = &files[0]
	}
	const suffix = "The provider rejected bytes already normalized by the harness; PNG, JPEG, WebP, and GIF remain supported input formats."
	if target != nil {
		return fmt.Sprintf("DeepSeek rejected normalized image %s: %s. ", normalizedImageFacts(*target), providerMessage) + suffix
	}
	seen := map[string]int{}
	candidates := []usedRequestFile{}
	for _, file := range files {
		key := fmt.Sprintf("%s\x00%d\x00%d", file.version.VariantID, file.location.Message, file.location.Image)
		if at, ok := seen[key]; ok {
			candidates[at] = file
			continue
		}
		seen[key] = len(candidates)
		candidates = append(candidates, file)
	}
	facts := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		facts = append(facts, normalizedImageFacts(candidate))
	}
	return fmt.Sprintf("DeepSeek rejected a normalized request image: %s. Candidate images: ", providerMessage) +
		strings.Join(facts, "; ") + ". " + suffix
}

// requestImages are the prepared image versions in first-reference order
// (DSH's insertion-ordered Map).
type requestImages struct {
	ids      []llm.AttachmentID
	versions map[llm.AttachmentID]llm.RequestImageAttachment
}

func newRequestImages() *requestImages {
	return &requestImages{versions: map[llm.AttachmentID]llm.RequestImageAttachment{}}
}

func (r *requestImages) set(id llm.AttachmentID, version llm.RequestImageAttachment) {
	if _, exists := r.versions[id]; !exists {
		r.ids = append(r.ids, id)
	}
	r.versions[id] = version
}

// RequestFiles is the Files state owned by one model request, including at
// most one stale-id retry.
type RequestFiles struct {
	files      *DeepSeekFileStore
	connection DeepSeekFileConnection
	policy     DeepSeekFilePolicy
	signal     context.Context
	activity   func()

	used    []usedRequestFile
	retried bool
	backoff FileRequestBackoff
}

// NewRequestFiles builds the request-owned Files state.
func NewRequestFiles(files *DeepSeekFileStore, connection DeepSeekFileConnection, policy DeepSeekFilePolicy, signal context.Context, activity func()) *RequestFiles {
	return &RequestFiles{files: files, connection: connection, policy: policy, signal: signal, activity: activity}
}

// BeginAttempt resets occurrence tracking before serializing the next HTTP attempt.
func (r *RequestFiles) BeginAttempt() { r.used = nil }

// resolveAll resolves each distinct attachment once. A failed resolution
// cancels its sibling waits.
func (r *RequestFiles) resolveAll(images *requestImages) (map[llm.AttachmentID]DeepSeekFileID, error) {
	ids := map[llm.AttachmentID]DeepSeekFileID{}
	var mu sync.Mutex
	next := 0
	batch, abort := context.WithCancelCause(r.signal)
	defer abort(nil)
	worker := func() {
		for {
			mu.Lock()
			if next >= len(images.ids) {
				mu.Unlock()
				return
			}
			id := images.ids[next]
			next++
			mu.Unlock()
			if batch.Err() != nil {
				return
			}
			limit, err := timeout.NewDeadline(batch, r.policy.UploadTimeoutMs, FilesAPITimeout)
			if err != nil {
				abort(&FileResolutionFailure{Cause: err})
				return
			}
			result, err := r.files.EnsureUploaded(limit.Signal, images.versions[id], r.connection, r.policy, &r.backoff)
			limit.Dispose()
			if err != nil {
				abort(&FileResolutionFailure{Cause: err})
				return
			}
			mu.Lock()
			ids[id] = result.Record.FileID
			mu.Unlock()
			r.activity()
		}
	}
	workers := min(len(images.ids), r.policy.UploadConcurrency)
	var wait sync.WaitGroup
	for range workers {
		wait.Go(worker)
	}
	wait.Wait()
	if r.signal.Err() != nil {
		return nil, context.Cause(r.signal)
	}
	if batch.Err() != nil {
		return nil, context.Cause(batch)
	}
	return ids, nil
}

// record records one image occurrence in wire order for provider diagnostics.
func (r *RequestFiles) record(version llm.RequestImageAttachment, fileID DeepSeekFileID, location ImageWireLocation) {
	r.used = append(r.used, usedRequestFile{version: version, fileID: fileID, location: location})
}

// retry invalidates every rejected mapping in one index update; only the
// first stale-id response permits another request.
func (r *RequestFiles) retry(detail string) (bool, error) {
	if len(r.used) == 0 || !providerRejectedFileID(detail) {
		return false, nil
	}
	stale := staleMappings(r.used, detail)
	generations := make([]FileGeneration, 0, len(stale))
	for _, file := range stale {
		generations = append(generations, FileGeneration{VariantID: file.version.VariantID, FileID: file.fileID})
	}
	if err := r.files.Invalidate(generations, r.connection); err != nil {
		return false, err
	}
	if r.retried {
		return false, nil
	}
	r.retried = true
	return true, nil
}

// errorMessage attributes a normalized-image rejection to the actual uploaded
// image occurrences.
func (r *RequestFiles) errorMessage(status int, message, detail string) string {
	if status == 400 && len(r.used) > 0 && providerRejectedNormalizedImage(detail) {
		return normalizedImageDiagnostic(r.used, message, detail)
	}
	return message
}
