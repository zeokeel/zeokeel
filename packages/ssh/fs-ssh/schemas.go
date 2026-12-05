// Go-only companion of DSH packages/ssh/ssh/src/schemas.ts: the strict
// response schemas only the filesystem provider consumes (`infoSchema`,
// `pathInfoSchema`, `entriesSchema`, `writeResultSchema`,
// `writeBytesResultSchema`, `editResultSchema`, `deleteResultSchema`,
// `moveResultSchema`) plus the inline `fs.next` and `z.base64()` schemas of
// src/index.ts. Unknown keys are rejected as zod `.strict()` does.

package fsssh

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"

	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/ssh/ssh"
)

func invalid(format string, args ...any) error {
	return &ssh.ValidationError{Message: fmt.Sprintf(format, args...)}
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

func strictObject(raw json.RawMessage, allowed ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if isNull(raw) || json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, invalid("Invalid input: expected object")
	}
	for key := range fields {
		if !slices.Contains(allowed, key) {
			return nil, invalid("Unrecognized key: %q", key)
		}
	}
	return fields, nil
}

func requiredString(fields map[string]json.RawMessage, key string) (string, error) {
	raw, ok := fields[key]
	if !ok {
		return "", invalid("Invalid input: expected string at %s", key)
	}
	return parseString(raw, key)
}

func parseString(raw json.RawMessage, key string) (string, error) {
	var value string
	if isNull(raw) || json.Unmarshal(raw, &value) != nil {
		return "", invalid("Invalid input: expected string at %s", key)
	}
	return value, nil
}

func nullableString(fields map[string]json.RawMessage, key string) (*string, error) {
	raw, ok := fields[key]
	if !ok {
		return nil, invalid("Invalid input: expected string or null at %s", key)
	}
	if isNull(raw) {
		return nil, nil
	}
	value, err := parseString(raw, key)
	return &value, err
}

func enumString(fields map[string]json.RawMessage, key string, values ...string) (string, error) {
	value, err := requiredString(fields, key)
	if err != nil || !slices.Contains(values, value) {
		return "", invalid("Invalid option at %s", key)
	}
	return value, nil
}

func optionalSize(fields map[string]json.RawMessage) (*int64, error) {
	raw, ok := fields["size"]
	if !ok {
		return nil, nil
	}
	var value float64
	if isNull(raw) || json.Unmarshal(raw, &value) != nil || value < 0 {
		return nil, invalid("Invalid input at size")
	}
	size := int64(value)
	return &size, nil
}

// parseInfo is `infoSchema.nullable()` (nil = null).
func parseInfo(raw json.RawMessage) (*dshfs.FsInfo, error) {
	if isNull(raw) {
		return nil, nil
	}
	fields, err := strictObject(raw, "version", "type", "size")
	if err != nil {
		return nil, err
	}
	var info dshfs.FsInfo
	version, err := requiredString(fields, "version")
	if err != nil {
		return nil, err
	}
	info.Version = dshfs.FsVersion(version)
	if info.Type, err = enumString(fields, "type", "file", "directory", "other"); err != nil {
		return nil, err
	}
	if info.Size, err = optionalSize(fields); err != nil {
		return nil, err
	}
	return &info, nil
}

// parsePathInfo is `pathInfoSchema.nullable()` (nil = null).
func parsePathInfo(raw json.RawMessage) (*dshfs.FsPathInfo, error) {
	if isNull(raw) {
		return nil, nil
	}
	fields, err := strictObject(raw, "version", "type", "size")
	if err != nil {
		return nil, err
	}
	var info dshfs.FsPathInfo
	version, err := requiredString(fields, "version")
	if err != nil {
		return nil, err
	}
	info.Version = dshfs.FsVersion(version)
	if info.Type, err = enumString(fields, "type", "file", "directory", "symlink", "other"); err != nil {
		return nil, err
	}
	if info.Size, err = optionalSize(fields); err != nil {
		return nil, err
	}
	return &info, nil
}

// parseEntries is `entriesSchema`.
func parseEntries(raw json.RawMessage) ([]dshfs.FsDirEntry, error) {
	var items []json.RawMessage
	if isNull(raw) || json.Unmarshal(raw, &items) != nil {
		return nil, invalid("Invalid input: expected array")
	}
	entries := make([]dshfs.FsDirEntry, 0, len(items))
	for _, item := range items {
		fields, err := strictObject(item, "name", "type", "target", "version", "size")
		if err != nil {
			return nil, err
		}
		var entry dshfs.FsDirEntry
		if entry.Name, err = requiredString(fields, "name"); err != nil {
			return nil, err
		}
		if entry.Type, err = enumString(fields, "type", "file", "directory", "other"); err != nil {
			return nil, err
		}
		rawTarget, ok := fields["target"]
		if !ok {
			return nil, invalid("Invalid input: expected object at target")
		}
		if entry.Target, err = ssh.ParseTarget(rawTarget); err != nil {
			return nil, err
		}
		if rawVersion, ok := fields["version"]; ok {
			version, err := parseString(rawVersion, "version")
			if err != nil {
				return nil, err
			}
			v := dshfs.FsVersion(version)
			entry.Version = &v
		}
		if entry.Size, err = optionalSize(fields); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func parseWriteResultFields(raw json.RawMessage) (dshfs.FsWriteOutcome, error) {
	fields, err := strictObject(raw, "operation", "version", "before", "after")
	if err != nil {
		return dshfs.FsWriteOutcome{}, err
	}
	var out dshfs.FsWriteOutcome
	if out.Operation, err = enumString(fields, "operation", "create", "update"); err != nil {
		return out, err
	}
	version, err := requiredString(fields, "version")
	if err != nil {
		return out, err
	}
	out.Version = dshfs.FsVersion(version)
	if out.Before, err = nullableString(fields, "before"); err != nil {
		return out, err
	}
	out.After, err = requiredString(fields, "after")
	return out, err
}

// parseWriteResult is `writeResultSchema`.
func parseWriteResult(raw json.RawMessage) (dshfs.FsWriteOutcome, error) {
	return parseWriteResultFields(raw)
}

// parseWriteBytesResult is `writeBytesResultSchema`.
func parseWriteBytesResult(raw json.RawMessage) (dshfs.FsWriteBytesOutcome, error) {
	fields, err := strictObject(raw, "operation", "version")
	if err != nil {
		return dshfs.FsWriteBytesOutcome{}, err
	}
	var out dshfs.FsWriteBytesOutcome
	if out.Operation, err = enumString(fields, "operation", "create", "update"); err != nil {
		return out, err
	}
	version, err := requiredString(fields, "version")
	out.Version = dshfs.FsVersion(version)
	return out, err
}

// parseEditResult is `editResultSchema`.
func parseEditResult(raw json.RawMessage) (dshfs.FsEditOutcome, error) {
	fields, err := strictObject(raw, "version", "before", "after")
	if err != nil {
		return dshfs.FsEditOutcome{}, err
	}
	var out dshfs.FsEditOutcome
	version, err := requiredString(fields, "version")
	if err != nil {
		return out, err
	}
	out.Version = dshfs.FsVersion(version)
	if out.Before, err = requiredString(fields, "before"); err != nil {
		return out, err
	}
	out.After, err = requiredString(fields, "after")
	return out, err
}

// parseDeleteResult is `deleteResultSchema`.
func parseDeleteResult(raw json.RawMessage) (dshfs.FsDeleteOutcome, error) {
	fields, err := strictObject(raw, "before")
	if err != nil {
		return dshfs.FsDeleteOutcome{}, err
	}
	before, err := nullableString(fields, "before")
	return dshfs.FsDeleteOutcome{Before: before}, err
}

// parseMoveResult is `moveResultSchema` (discriminated on sourceDeleted).
func parseMoveResult(raw json.RawMessage) (dshfs.FsMoveOutcome, error) {
	var probe struct {
		SourceDeleted *bool `json:"sourceDeleted"`
	}
	_ = json.Unmarshal(raw, &probe)
	if probe.SourceDeleted == nil {
		return dshfs.FsMoveOutcome{}, invalid("Invalid discriminator value at sourceDeleted")
	}
	allowed := []string{"sourceBefore", "destination", "sourceDeleted"}
	if !*probe.SourceDeleted {
		allowed = append(allowed, "sourceFailure")
	}
	fields, err := strictObject(raw, allowed...)
	if err != nil {
		return dshfs.FsMoveOutcome{}, err
	}
	out := dshfs.FsMoveOutcome{SourceDeleted: *probe.SourceDeleted}
	if out.SourceBefore, err = nullableString(fields, "sourceBefore"); err != nil {
		return out, err
	}
	rawDestination, ok := fields["destination"]
	if !ok {
		return out, invalid("Invalid input: expected object at destination")
	}
	if out.Destination, err = parseWriteResultFields(rawDestination); err != nil {
		return out, err
	}
	if !out.SourceDeleted {
		rawFailure, ok := fields["sourceFailure"]
		if !ok {
			return out, invalid("Invalid input: expected object at sourceFailure")
		}
		failure, err := strictObject(rawFailure, "code", "message")
		if err != nil {
			return out, err
		}
		code, err := enumString(failure, "code", dshfs.FS_ERROR_CODES...)
		if err != nil {
			return out, err
		}
		message, err := requiredString(failure, "message")
		if err != nil {
			return out, err
		}
		out.SourceFailure = &dshfs.FsMoveSourceFailure{Code: code, Message: message}
	}
	return out, nil
}

// textChunk is the inline `fs.next` result schema.
type textChunk struct {
	Done  bool
	Value string
}

func parseTextChunk(raw json.RawMessage) (textChunk, error) {
	fields, err := strictObject(raw, "done", "value")
	if err != nil {
		return textChunk{}, err
	}
	rawDone, ok := fields["done"]
	var chunk textChunk
	if !ok || isNull(rawDone) || json.Unmarshal(rawDone, &chunk.Done) != nil {
		return chunk, invalid("Invalid input: expected boolean at done")
	}
	chunk.Value, err = requiredString(fields, "value")
	return chunk, err
}

// parseTextStreamID is `textStreamIdSchema`.
func parseTextStreamID(raw json.RawMessage) (ssh.SshTextStreamId, error) {
	value, err := parseString(raw, "id")
	if err != nil {
		return "", err
	}
	return ssh.ParseTextStreamID(value)
}

// parseBase64 is `z.base64()` decoded with Buffer.from(…, 'base64').
func parseBase64(raw json.RawMessage) ([]byte, error) {
	value, err := parseString(raw, "data")
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil {
		return nil, invalid("Invalid base64-encoded string")
	}
	return data, nil
}

// parseNull is `z.null()`.
func parseNull(raw json.RawMessage) (struct{}, error) { return ssh.Null(raw) }
