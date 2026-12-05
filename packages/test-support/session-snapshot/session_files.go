// Port of DSH packages/test-support/session-snapshot/src/session-files.ts.
//
// Immutable Session-generation filenames used by recorded-session fixtures.

package sessionsnapshot

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	sf "github.com/zeokeel/zeokeel/packages/session/session-format"
)

// SessionFixtureFile is one canonical recorded-session fixture filename.
type SessionFixtureFile struct {
	// Index is the parent `0` or a positive child/ordinal slot.
	Index int
	// Version is the physical format generation; zero is encoded by omission.
	Version int
	// Name is the canonical filename.
	Name string
}

// PersistedSessionFile is one canonical persistence filename.
type PersistedSessionFile struct {
	// Version is the physical format generation.
	Version int
	// Compression is `raw` or `zstd`.
	Compression string
	// Name is the canonical basename.
	Name string
}

// fixtureFilePattern matches `session[.N][.vN].jsonl`.
var fixtureFilePattern = regexp.MustCompile(`^session(?:\.([1-9][0-9]*))?(?:\.v([1-9][0-9]*))?\.jsonl$`)

// SessionFixtureName returns the canonical fixture filename.
func SessionFixtureName(index, version int) (string, error) {
	if index < 0 {
		return "", errors.New("session fixture index must be a non-negative safe integer")
	}
	if version < 0 {
		return "", errors.New("Session format version must be a non-negative safe integer")
	}
	ordinal := ""
	if index != 0 {
		ordinal = fmt.Sprintf(".%d", index)
	}
	generation := ""
	if version != 0 {
		generation = fmt.Sprintf(".v%d", version)
	}
	return "session" + ordinal + generation + ".jsonl", nil
}

// WriterSnapshotName names the native-writer oracle for a retained historical
// replay role.
func WriterSnapshotName(index int) (string, error) {
	if index < 0 {
		return "", errors.New("writer snapshot index must be a non-negative safe integer")
	}
	if index == 0 {
		return "writer.expected.jsonl", nil
	}
	return fmt.Sprintf("writer.%d.expected.jsonl", index), nil
}

// ParseSessionFixtureName parses one canonical fixture basename; ok is false
// for unrelated files and the error is non-nil for a malformed session name.
func ParseSessionFixtureName(name string) (SessionFixtureFile, bool, error) {
	match := fixtureFilePattern.FindStringSubmatch(name)
	if match == nil {
		if strings.HasPrefix(name, "session") && strings.HasSuffix(name, ".jsonl") {
			return SessionFixtureFile{}, false, fmt.Errorf("invalid session fixture name: %s", name)
		}
		return SessionFixtureFile{}, false, nil
	}
	index := 0
	if match[1] != "" {
		parsed, err := strconv.Atoi(match[1])
		if err != nil {
			return SessionFixtureFile{}, false, fmt.Errorf("invalid session fixture name: %s", name)
		}
		index = parsed
	}
	version := 0
	if match[2] != "" {
		parsed, err := strconv.Atoi(match[2])
		if err != nil {
			return SessionFixtureFile{}, false, fmt.Errorf("invalid session fixture name: %s", name)
		}
		version = parsed
	}
	return SessionFixtureFile{Index: index, Version: version, Name: name}, true, nil
}

// SessionFixtureFiles selects the highest generation for every parent/ordinal
// fixture role. Older generations remain in the directory but do not count as
// extra Sessions.
func SessionFixtureFiles(names []string) ([]SessionFixtureFile, error) {
	selected := map[int]SessionFixtureFile{}
	identities := map[string]bool{}
	for _, name := range names {
		fixture, ok, err := ParseSessionFixtureName(name)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		identity := fmt.Sprintf("%d/%d", fixture.Index, fixture.Version)
		if identities[identity] {
			return nil, fmt.Errorf("duplicate session fixture generation: %s", name)
		}
		identities[identity] = true
		previous, seen := selected[fixture.Index]
		if !seen || fixture.Version > previous.Version {
			selected[fixture.Index] = fixture
		}
	}
	primary, ok := selected[0]
	if !ok {
		return nil, errors.New("missing parent session fixture")
	}
	ordered := make([]SessionFixtureFile, 0, len(selected))
	for _, fixture := range selected {
		ordered = append(ordered, fixture)
	}
	sort.SliceStable(ordered, func(left, right int) bool { return ordered[left].Index < ordered[right].Index })
	for offset, fixture := range ordered {
		if fixture.Index != offset {
			return nil, fmt.Errorf("session fixture roles must be contiguous: expected index %d, found %s", offset, fixture.Name)
		}
	}
	_ = primary
	return ordered, nil
}

// SessionFixtureNames validates and orders a scenario directory's selected
// Session fixture filenames.
func SessionFixtureNames(names []string) ([]string, error) {
	files, err := SessionFixtureFiles(names)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(files))
	for _, file := range files {
		out = append(out, file.Name)
	}
	return out, nil
}

// SessionHeaderVersion reads the declared physical generation from one Session
// JSONL header.
func SessionHeaderVersion(content, label string) (int, error) {
	line := firstNonEmptyLine(content)
	if line == "" {
		return 0, fmt.Errorf("%s: session fixture is empty", label)
	}
	var decoded any
	if err := json.Unmarshal([]byte(line), &decoded); err != nil {
		return 0, fmt.Errorf("%s: session header contains invalid JSON", label)
	}
	object, ok := decoded.(map[string]any)
	if !ok || object["type"] != "session" {
		return 0, fmt.Errorf("%s: first record must be a Session header", label)
	}
	version, ok := nonNegativeInteger(object["version"])
	if !ok {
		return 0, fmt.Errorf("%s: Session header version must be a non-negative safe integer", label)
	}
	return version, nil
}

// AssertSessionFixtureVersion requires one fixture's canonical filename
// generation to equal its header.
func AssertSessionFixtureVersion(name, content string) (int, error) {
	fixture, ok, err := ParseSessionFixtureName(name)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("not a session fixture name: %s", name)
	}
	if first := firstNonEmptyLine(content); first != "" {
		var decoded any
		if json.Unmarshal([]byte(first), &decoded) == nil {
			if object, ok := decoded.(map[string]any); ok && object["type"] == "session" {
				if _, hasVersion := object["version"]; !hasVersion {
					if fixture.Version != 0 {
						return 0, fmt.Errorf("%s: a versionless projected Session header is format v0", name)
					}
					return 0, nil
				}
			}
		}
	}
	headerVersion, err := SessionHeaderVersion(content, name)
	if err != nil {
		return 0, err
	}
	if headerVersion != fixture.Version {
		return 0, fmt.Errorf("%s: filename declares Session format v%d, header declares v%d", name, fixture.Version, headerVersion)
	}
	return headerVersion, nil
}

// PersistedSessionFilename returns the canonical persistence basename.
func PersistedSessionFilename(version int, compression string) (string, error) {
	name, err := sf.SessionFormatLogFilename(float64(version))
	if err != nil {
		return "", err
	}
	if compression == "zstd" {
		name += ".zstd"
	}
	return name, nil
}

// ParsePersistedSessionFilename parses a canonical persistence basename; ok is
// false for noise and noncanonical names.
func ParsePersistedSessionFilename(name string) (PersistedSessionFile, bool) {
	compression := "raw"
	stripped := name
	if strings.HasSuffix(name, ".zstd") {
		compression = "zstd"
		stripped = strings.TrimSuffix(name, ".zstd")
	}
	version, ok := sf.ParseSessionFormatLogFilename(stripped)
	if !ok {
		return PersistedSessionFile{}, false
	}
	return PersistedSessionFile{Version: version, Compression: compression, Name: name}, true
}

// LatestPersistedSessionPaths selects one highest-generation persistence path
// per physical Session directory.
func LatestPersistedSessionPaths(paths []string, compression string) []string {
	type selectedPath struct {
		path    string
		version int
	}
	selected := map[string]selectedPath{}
	for _, candidate := range paths {
		parsed, ok := ParsePersistedSessionFilename(filepath.Base(candidate))
		if !ok || parsed.Compression != compression {
			continue
		}
		directory := filepath.Dir(candidate)
		previous, seen := selected[directory]
		if !seen || parsed.Version > previous.version {
			selected[directory] = selectedPath{path: candidate, version: parsed.Version}
		}
	}
	out := make([]string, 0, len(selected))
	for _, entry := range selected {
		out = append(out, entry.path)
	}
	sort.Strings(out)
	return out
}

// AssertPersistedSessionVersion requires one persistence basename's generation
// to equal its Session header.
func AssertPersistedSessionVersion(name, content string) (int, error) {
	persisted, ok := ParsePersistedSessionFilename(name)
	if !ok {
		return 0, fmt.Errorf("not a canonical Session persistence filename: %s", name)
	}
	headerVersion, err := SessionHeaderVersion(content, name)
	if err != nil {
		return 0, err
	}
	if headerVersion != persisted.Version {
		return 0, fmt.Errorf("%s: filename declares Session format v%d, header declares v%d", name, persisted.Version, headerVersion)
	}
	return headerVersion, nil
}

// firstNonEmptyLine returns the first non-blank line.
func firstNonEmptyLine(content string) string {
	for _, line := range splitLines(content) {
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}
