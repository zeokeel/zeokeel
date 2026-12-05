// Port of DSH packages/llm/llm-deepseek/src/upload-index.ts.
//
// Durable DeepSeek attachment-to-file-id index, shared byte-for-byte with
// DSH (`DSH_HOME/llm-deepseek/files-v3.json`).

package llmdeepseek

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/packages/llm/llm"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// DeepSeekUploadRecord is one durable remote upload mapping. Unix times are
// milliseconds. Field order is the on-disk order.
type DeepSeekUploadRecord struct {
	Scope DeepSeekFileScope `json:"scope"`
	// AttachmentID is the normalized attachment the uploaded request version was derived from.
	AttachmentID llm.AttachmentID `json:"attachmentId"`
	// VariantID is the complete request transformation identity.
	VariantID llm.ImageVariantID `json:"variantId"`
	FileID    DeepSeekFileID     `json:"fileId"`
	Bytes     float64            `json:"bytes"`
	CreatedAt float64            `json:"createdAt"`
	ExpiresAt float64            `json:"expiresAt"`
}

type storedIndex struct {
	FormatVersion int                    `json:"formatVersion"`
	Records       []DeepSeekUploadRecord `json:"records"`
}

type invalidUploadIndexError struct{ message string }

func (e *invalidUploadIndexError) Error() string { return e.message }

// UploadIndexCommit is the candidate commit outcome when another process
// already published a reusable upload.
type UploadIndexCommit struct {
	Record   DeepSeekUploadRecord
	Accepted bool
}

// DeepSeekFileScopeOf derives a non-secret stable index namespace without
// persisting or logging authentication headers (DSH `deepSeekFileScope`).
func DeepSeekFileScopeOf(baseURL, credentials string) DeepSeekFileScope {
	digest := sha256.New()
	digest.Write([]byte(strings.TrimRight(baseURL, "/")))
	digest.Write([]byte{0})
	digest.Write([]byte(credentials))
	return DeepSeekFileScope(hex.EncodeToString(digest.Sum(nil)))
}

var (
	scopePattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	digestPattern  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	errUploadIndex = func(message string) error { return &invalidUploadIndexError{message} }
)

func parseRecord(value any) (DeepSeekUploadRecord, error) {
	record, ok := value.(map[string]any)
	if !ok {
		return DeepSeekUploadRecord{}, errUploadIndex("llm-deepseek: upload index contains a non-object record")
	}
	scope, _ := record["scope"].(string)
	attachmentID, _ := record["attachmentId"].(string)
	variantID, _ := record["variantId"].(string)
	fileID, _ := record["fileId"].(string)
	number := func(key string) (float64, bool) {
		value, ok := record[key].(float64)
		return value, ok && isSafeInteger(value) && value >= 0
	}
	bytes, bytesOK := number("bytes")
	createdAt, createdOK := number("createdAt")
	expiresAt, expiresOK := number("expiresAt")
	if !scopePattern.MatchString(scope) || !digestPattern.MatchString(attachmentID) || !digestPattern.MatchString(variantID) ||
		fileID == "" || !bytesOK || !createdOK || !expiresOK {
		return DeepSeekUploadRecord{}, errUploadIndex("llm-deepseek: upload index contains an invalid record")
	}
	return DeepSeekUploadRecord{
		Scope: DeepSeekFileScope(scope), AttachmentID: llm.AttachmentID(attachmentID), VariantID: llm.ImageVariantID(variantID),
		FileID: DeepSeekFileID(fileID), Bytes: bytes, CreatedAt: createdAt, ExpiresAt: expiresAt,
	}, nil
}

func parseIndex(text []byte) (storedIndex, error) {
	var value any
	if err := json.Unmarshal(text, &value); err != nil {
		return storedIndex{}, errUploadIndex("llm-deepseek: upload index is not valid JSON")
	}
	index, ok := value.(map[string]any)
	if !ok {
		return storedIndex{}, errUploadIndex("llm-deepseek: upload index is not an object")
	}
	list, isList := index["records"].([]any)
	if index["formatVersion"] != float64(3) || !isList {
		return storedIndex{}, errUploadIndex("llm-deepseek: unsupported upload index format")
	}
	records := make([]DeepSeekUploadRecord, 0, len(list))
	keys := map[string]bool{}
	for _, item := range list {
		record, err := parseRecord(item)
		if err != nil {
			return storedIndex{}, err
		}
		records = append(records, record)
	}
	for _, record := range records {
		key := string(record.Scope) + "\x00" + string(record.VariantID)
		if keys[key] {
			return storedIndex{}, errUploadIndex("llm-deepseek: upload index contains duplicate mappings")
		}
		keys[key] = true
	}
	return storedIndex{FormatVersion: 3, Records: records}, nil
}

func reusable(record DeepSeekUploadRecord, now, refreshMarginMs float64) bool {
	return record.ExpiresAt-now > refreshMarginMs
}

// DeepSeekUploadIndex is the atomic local index shared by every DeepSeek
// session in this harness home.
type DeepSeekUploadIndex struct {
	// Path is the absolute owner-private JSON index path.
	Path string
}

// NewDeepSeekUploadIndex opens the index at path; "" uses
// `DSH_HOME/llm-deepseek/files-v3.json`.
func NewDeepSeekUploadIndex(path string) *DeepSeekUploadIndex {
	if path == "" {
		path = homepaths.DshHomePath("llm-deepseek", "files-v3.json")
	}
	return &DeepSeekUploadIndex{Path: path}
}

func (x *DeepSeekUploadIndex) load(ctx context.Context) (storedIndex, error) {
	if ctx != nil && ctx.Err() != nil {
		return storedIndex{}, context.Cause(ctx)
	}
	text, err := os.ReadFile(x.Path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return storedIndex{FormatVersion: 3, Records: []DeepSeekUploadRecord{}}, nil
		}
		return storedIndex{}, err
	}
	index, err := parseIndex(text)
	if err != nil {
		var invalid *invalidUploadIndexError
		if errors.As(err, &invalid) {
			return storedIndex{FormatVersion: 3, Records: []DeepSeekUploadRecord{}}, nil
		}
		return storedIndex{}, err
	}
	return index, nil
}

func (x *DeepSeekUploadIndex) save(index storedIndex) error {
	if index.Records == nil {
		index.Records = []DeepSeekUploadRecord{}
	}
	encoded, err := jsJSONIndent(index, "  ")
	if err != nil {
		return err
	}
	return atomicwrite.WriteFileAtomic(x.Path, append(encoded, '\n'), atomicwrite.WriteFileAtomicOptions{Mode: 0o600, DirMode: 0o700})
}

// Get reads one reusable mapping (nil when absent or not reusable).
func (x *DeepSeekUploadIndex) Get(ctx context.Context, scope DeepSeekFileScope, variantID llm.ImageVariantID, now, refreshMarginMs float64) (*DeepSeekUploadRecord, error) {
	index, err := x.load(ctx)
	if err != nil {
		return nil, err
	}
	for _, record := range index.Records {
		if record.Scope == scope && record.VariantID == variantID {
			if reusable(record, now, refreshMarginMs) {
				return &record, nil
			}
			return nil, nil
		}
	}
	return nil, nil
}

func (x *DeepSeekUploadIndex) locked(operation func() (UploadIndexCommit, error)) (UploadIndexCommit, error) {
	if err := os.MkdirAll(filepath.Dir(x.Path), 0o700); err != nil {
		return UploadIndexCommit{}, err
	}
	return atomicwrite.WithFileLock(context.Background(), x.Path, operation, atomicwrite.FileLockOptions{})
}

// Commit publishes a completed upload unless another process already
// published a reusable mapping.
func (x *DeepSeekUploadIndex) Commit(candidate DeepSeekUploadRecord, now, refreshMarginMs float64) (UploadIndexCommit, error) {
	return x.locked(func() (UploadIndexCommit, error) {
		index, err := x.load(nil)
		if err != nil {
			return UploadIndexCommit{}, err
		}
		for _, record := range index.Records {
			if record.Scope == candidate.Scope && record.VariantID == candidate.VariantID && reusable(record, now, refreshMarginMs) {
				return UploadIndexCommit{Record: record, Accepted: false}, nil
			}
		}
		records := []DeepSeekUploadRecord{}
		for _, record := range index.Records {
			if reusable(record, now, refreshMarginMs) && !(record.Scope == candidate.Scope && record.VariantID == candidate.VariantID) {
				records = append(records, record)
			}
		}
		records = append(records, candidate)
		if err := x.save(storedIndex{FormatVersion: 3, Records: records}); err != nil {
			return UploadIndexCommit{}, err
		}
		return UploadIndexCommit{Record: candidate, Accepted: true}, nil
	})
}

// FileGeneration names one exact remote generation of a request image.
type FileGeneration struct {
	VariantID llm.ImageVariantID
	FileID    DeepSeekFileID
}

// Remove removes exact mappings in one locked rewrite without deleting
// concurrently installed successors.
func (x *DeepSeekUploadIndex) Remove(scope DeepSeekFileScope, generations []FileGeneration) error {
	invalidated := map[FileGeneration]bool{}
	for _, generation := range generations {
		invalidated[generation] = true
	}
	_, err := x.locked(func() (UploadIndexCommit, error) {
		index, err := x.load(nil)
		if err != nil {
			return UploadIndexCommit{}, err
		}
		records := []DeepSeekUploadRecord{}
		for _, record := range index.Records {
			if !(record.Scope == scope && invalidated[FileGeneration{record.VariantID, record.FileID}]) {
				records = append(records, record)
			}
		}
		if len(records) != len(index.Records) {
			return UploadIndexCommit{}, x.save(storedIndex{FormatVersion: 3, Records: records})
		}
		return UploadIndexCommit{}, nil
	})
	return err
}

// Clear removes every local mapping for one remote namespace.
func (x *DeepSeekUploadIndex) Clear(scope DeepSeekFileScope) error {
	_, err := x.locked(func() (UploadIndexCommit, error) {
		index, err := x.load(nil)
		if err != nil {
			return UploadIndexCommit{}, err
		}
		records := []DeepSeekUploadRecord{}
		for _, record := range index.Records {
			if record.Scope != scope {
				records = append(records, record)
			}
		}
		if len(records) != len(index.Records) {
			return UploadIndexCommit{}, x.save(storedIndex{FormatVersion: 3, Records: records})
		}
		return UploadIndexCommit{}, nil
	})
	return err
}
