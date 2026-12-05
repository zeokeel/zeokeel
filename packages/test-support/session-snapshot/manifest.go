// Port of DSH packages/test-support/session-snapshot/src/manifest.ts.
//
// Parse and validate one recorded-session snapshot manifest without admitting
// YAML tags or unknown fields.

package sessionsnapshot

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// SnapshotProfile is a public profile used to control a scenario.
type SnapshotProfile = string

// Profiles.
const (
	ProfileHeadless   SnapshotProfile = "headless"
	ProfileSDK        SnapshotProfile = "sdk"
	ProfileSDKMinimal SnapshotProfile = "sdk-minimal"
	ProfileACP        SnapshotProfile = "acp"
	ProfileWeb        SnapshotProfile = "web"
)

// SnapshotRecording is how a canonical session may be regenerated.
type SnapshotRecording = string

// Recordings.
const (
	RecordingLive     SnapshotRecording = "live"
	RecordingAuthored SnapshotRecording = "authored"
)

// SnapshotPlatform is a host requirement for a scenario's controller.
type SnapshotPlatform = string

// Platforms.
const (
	PlatformPosix SnapshotPlatform = "posix"
	PlatformPwsh  SnapshotPlatform = "pwsh"
)

// SnapshotPermission is a deployment permission preset.
type SnapshotPermission = string

// Permissions.
const (
	PermissionReadOnly         SnapshotPermission = "read-only"
	PermissionWorkspaceWrite   SnapshotPermission = "workspace-write"
	PermissionDangerFullAccess SnapshotPermission = "danger-full-access"
)

// SnapshotSessionFormatCoverage is a historical behavior a retained scenario
// exercises.
type SnapshotSessionFormatCoverage = string

// Session-format coverages.
const (
	CoverageMultiHop          SnapshotSessionFormatCoverage = "multi-hop"
	CoveragePackedRow         SnapshotSessionFormatCoverage = "packed-row"
	CoverageRetryFailure      SnapshotSessionFormatCoverage = "retry-failure"
	CoverageShippedProfile    SnapshotSessionFormatCoverage = "shipped-profile"
	CoverageAdjacentMigration SnapshotSessionFormatCoverage = "adjacent-migration"
	CoverageRetiredTools      SnapshotSessionFormatCoverage = "retired-tools"
)

// SnapshotHeaderManifest is request-header ownership metadata.
type SnapshotHeaderManifest struct {
	Class              string
	Pin                bool
	SystemPromptSource string
	ToolSchemasSource  string
	ChildSystemPrompts []int
	ChildToolSchemas   []int
	Changes            *int
	PromptChanges      *int
}

// SnapshotReplayManifest marks scenario behavior absent from the fixture.
type SnapshotReplayManifest struct {
	Override bool
}

// SnapshotWorkspaceManifest is scenario-local workspace metadata.
type SnapshotWorkspaceManifest struct {
	Setup  string
	Final  bool
	Parent string
}

// SnapshotInputAttachment is controller input the persisted session cannot
// retain.
type SnapshotInputAttachment struct {
	ID        string
	MediaType string
	Data      string
}

// SnapshotInputManifest is controller input bytes or rejected text.
type SnapshotInputManifest struct {
	Task        string
	Attachments []SnapshotInputAttachment
}

// SnapshotSessionReference is a read-only reference to another scenario's
// canonical session.
type SnapshotSessionReference struct {
	Source string
}

// SnapshotSessionFormatManifest is an explicit retained historical generation.
type SnapshotSessionFormatManifest struct {
	Version  int
	Coverage []SnapshotSessionFormatCoverage
}

// SnapshotManifest is the validated declarative scenario metadata.
type SnapshotManifest struct {
	Version       int
	Scenario      string
	Profile       SnapshotProfile
	Composition   string
	Recording     SnapshotRecording
	Header        *SnapshotHeaderManifest
	Replay        *SnapshotReplayManifest
	Platform      SnapshotPlatform
	Permission    SnapshotPermission
	Environment   map[string]string
	Workspace     *SnapshotWorkspaceManifest
	Input         *SnapshotInputManifest
	Session       *SnapshotSessionReference
	SessionFormat *SnapshotSessionFormatManifest
}

// SnapshotSessionWriteMode is a snapshot execution mode.
type SnapshotSessionWriteMode = string

// Write modes.
const (
	WriteModeReplay  SnapshotSessionWriteMode = "replay"
	WriteModeRecord  SnapshotSessionWriteMode = "record"
	WriteModeRefresh SnapshotSessionWriteMode = "refresh"
)

// namePattern matches a lower-kebab-case name.
var namePattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// envNamePattern matches an uppercase environment name.
var envNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// writesCurrentSessionFixtures reports whether one run writes current-writer
// Session fixtures for this scenario.
func writesCurrentSessionFixtures(manifest SnapshotManifest, mode SnapshotSessionWriteMode) bool {
	return mode != WriteModeReplay && manifest.Session == nil && manifest.SessionFormat == nil
}

// WritesCurrentSessionFixtures reports whether a write-capable mode tracks the
// current writer for this manifest.
func (m SnapshotManifest) WritesCurrentSessionFixtures(mode SnapshotSessionWriteMode) bool {
	return writesCurrentSessionFixtures(m, mode)
}

// ParseSnapshotManifest parses one `snapshot.yml` without admitting YAML tags
// or unknown fields.
func ParseSnapshotManifest(source, manifestPath string) (SnapshotManifest, error) {
	if manifestPath == "" {
		manifestPath = "snapshot.yml"
	}
	var decoded any
	if err := yaml.Unmarshal([]byte(source), &decoded); err != nil {
		return SnapshotManifest{}, fmt.Errorf("session-snapshot: %s: invalid YAML: %v", manifestPath, err)
	}
	manifest, err := decodeManifest(decoded)
	if err != nil {
		return SnapshotManifest{}, fmt.Errorf("session-snapshot: %s: %v", manifestPath, err)
	}
	return manifest, nil
}

// decodeManifest validates one decoded manifest document.
func decodeManifest(value any) (SnapshotManifest, error) {
	root, err := mapping(value, "manifest")
	if err != nil {
		return SnapshotManifest{}, err
	}
	if err := exactKeys(root, "manifest", "version", "scenario", "profile", "composition", "recording",
		"header", "replay", "platform", "permission", "environment", "workspace", "input", "session", "sessionFormat"); err != nil {
		return SnapshotManifest{}, err
	}
	if version, ok := root["version"]; !ok || version != 1 {
		if !ok || !isNumber(version, 1) {
			return SnapshotManifest{}, errors.New("manifest.version must equal 1")
		}
	}
	manifest := SnapshotManifest{Version: 1}
	if value, ok := root["scenario"]; ok {
		name, err := kebabName(value, "manifest.scenario")
		if err != nil {
			return SnapshotManifest{}, err
		}
		manifest.Scenario = name
	}
	profile, ok := root["profile"].(string)
	if !ok || !oneOf(profile, ProfileHeadless, ProfileSDK, ProfileSDKMinimal, ProfileACP, ProfileWeb) {
		return SnapshotManifest{}, errors.New("manifest.profile must be headless, sdk, sdk-minimal, acp, or web")
	}
	manifest.Profile = profile
	if value, ok := root["composition"]; ok {
		name, err := kebabName(value, "manifest.composition")
		if err != nil {
			return SnapshotManifest{}, err
		}
		manifest.Composition = name
	}
	if value, ok := root["recording"]; ok {
		recording, ok := value.(string)
		if !ok || !oneOf(recording, RecordingLive, RecordingAuthored) {
			return SnapshotManifest{}, errors.New("manifest.recording must be live or authored")
		}
		manifest.Recording = recording
	}
	if value, ok := root["header"]; ok {
		header, err := decodeHeaderManifest(value)
		if err != nil {
			return SnapshotManifest{}, err
		}
		manifest.Header = header
	}
	if value, ok := root["replay"]; ok {
		replay, err := mapping(value, "manifest.replay")
		if err != nil {
			return SnapshotManifest{}, err
		}
		if err := exactKeys(replay, "manifest.replay", "override"); err != nil {
			return SnapshotManifest{}, err
		}
		if flag, ok := replay["override"]; !ok || flag != true {
			return SnapshotManifest{}, errors.New("manifest.replay.override must equal true")
		}
		manifest.Replay = &SnapshotReplayManifest{Override: true}
	}
	if value, ok := root["platform"]; ok {
		platform, ok := value.(string)
		if !ok || !oneOf(platform, PlatformPosix, PlatformPwsh) {
			return SnapshotManifest{}, errors.New("manifest.platform must be posix or pwsh")
		}
		manifest.Platform = platform
	}
	if value, ok := root["permission"]; ok {
		permission, ok := value.(string)
		if !ok || !oneOf(permission, PermissionReadOnly, PermissionWorkspaceWrite, PermissionDangerFullAccess) {
			return SnapshotManifest{}, errors.New("manifest.permission must be read-only, workspace-write, or danger-full-access")
		}
		manifest.Permission = permission
	}
	if value, ok := root["environment"]; ok {
		environment, err := mapping(value, "manifest.environment")
		if err != nil {
			return SnapshotManifest{}, err
		}
		manifest.Environment = map[string]string{}
		for key, item := range environment {
			text, ok := item.(string)
			if !ok || !envNamePattern.MatchString(key) {
				return SnapshotManifest{}, errors.New("manifest.environment must map uppercase environment names to strings")
			}
			manifest.Environment[key] = text
		}
	}
	if value, ok := root["workspace"]; ok {
		workspace, err := decodeWorkspaceManifest(value)
		if err != nil {
			return SnapshotManifest{}, err
		}
		manifest.Workspace = workspace
	}
	if value, ok := root["input"]; ok {
		input, err := decodeInputManifest(value)
		if err != nil {
			return SnapshotManifest{}, err
		}
		manifest.Input = input
	}
	if value, ok := root["session"]; ok {
		session, err := mapping(value, "manifest.session")
		if err != nil {
			return SnapshotManifest{}, err
		}
		if err := exactKeys(session, "manifest.session", "source"); err != nil {
			return SnapshotManifest{}, err
		}
		source, ok := session["source"].(string)
		if !ok || strings.TrimSpace(source) == "" {
			return SnapshotManifest{}, errors.New("manifest.session.source must be a non-empty string")
		}
		if path.IsAbs(source) || strings.Contains(source, `\`) || strings.ContainsRune(source, 0) {
			return SnapshotManifest{}, errors.New("manifest.session.source must be a relative POSIX path")
		}
		manifest.Session = &SnapshotSessionReference{Source: source}
	}
	if value, ok := root["sessionFormat"]; ok {
		format, err := decodeSessionFormatManifest(value)
		if err != nil {
			return SnapshotManifest{}, err
		}
		if manifest.Session != nil {
			return SnapshotManifest{}, errors.New("manifest.sessionFormat is only valid when the scenario owns its Session fixtures")
		}
		manifest.SessionFormat = format
	}
	return manifest, nil
}

// decodeHeaderManifest validates the header block.
func decodeHeaderManifest(value any) (*SnapshotHeaderManifest, error) {
	header, err := mapping(value, "manifest.header")
	if err != nil {
		return nil, err
	}
	if err := exactKeys(header, "manifest.header", "class", "pin", "systemPromptSource", "toolSchemasSource",
		"childSystemPrompts", "childToolSchemas", "changes", "promptChanges"); err != nil {
		return nil, err
	}
	out := &SnapshotHeaderManifest{}
	class, err := kebabName(header["class"], "manifest.header.class")
	if err != nil {
		return nil, err
	}
	out.Class = class
	if value, ok := header["pin"]; ok {
		if flag, ok := value.(bool); !ok || !flag {
			return nil, errors.New("manifest.header.pin must equal true when present")
		}
		out.Pin = true
	}
	for _, field := range []string{"changes", "promptChanges"} {
		value, ok := header[field]
		if !ok {
			continue
		}
		count, ok := nonNegativeInteger(value)
		if !ok {
			return nil, fmt.Errorf("manifest.header.%s must be a non-negative integer", field)
		}
		if field == "changes" {
			out.Changes = &count
		} else {
			out.PromptChanges = &count
		}
	}
	if value, ok := header["systemPromptSource"]; ok {
		source, err := scenarioSource(value, "manifest.header.systemPromptSource")
		if err != nil {
			return nil, err
		}
		out.SystemPromptSource = source
	}
	if value, ok := header["toolSchemasSource"]; ok {
		source, err := scenarioSource(value, "manifest.header.toolSchemasSource")
		if err != nil {
			return nil, err
		}
		out.ToolSchemasSource = source
	}
	if value, ok := header["childSystemPrompts"]; ok {
		indexes, err := positiveIndexes(value, "manifest.header.childSystemPrompts")
		if err != nil {
			return nil, err
		}
		out.ChildSystemPrompts = indexes
	}
	if value, ok := header["childToolSchemas"]; ok {
		indexes, err := positiveIndexes(value, "manifest.header.childToolSchemas")
		if err != nil {
			return nil, err
		}
		out.ChildToolSchemas = indexes
	}
	return out, nil
}

// decodeWorkspaceManifest validates the workspace block.
func decodeWorkspaceManifest(value any) (*SnapshotWorkspaceManifest, error) {
	workspace, err := mapping(value, "manifest.workspace")
	if err != nil {
		return nil, err
	}
	if err := exactKeys(workspace, "manifest.workspace", "setup", "final", "parent"); err != nil {
		return nil, err
	}
	out := &SnapshotWorkspaceManifest{}
	if value, ok := workspace["setup"]; ok {
		name, err := kebabName(value, "manifest.workspace.setup")
		if err != nil {
			return nil, err
		}
		out.Setup = name
	}
	if value, ok := workspace["final"]; ok {
		if flag, ok := value.(bool); !ok || !flag {
			return nil, errors.New("manifest.workspace.final must equal true when present")
		}
		out.Final = true
	}
	if value, ok := workspace["parent"]; ok {
		if text, ok := value.(string); !ok || text != "outside-temp" {
			return nil, errors.New("manifest.workspace.parent must equal outside-temp")
		}
		out.Parent = "outside-temp"
	}
	if out.Setup == "" && !out.Final && out.Parent == "" {
		return nil, errors.New("manifest.workspace must not be empty")
	}
	return out, nil
}

// decodeInputManifest validates the input block.
func decodeInputManifest(value any) (*SnapshotInputManifest, error) {
	input, err := mapping(value, "manifest.input")
	if err != nil {
		return nil, err
	}
	if err := exactKeys(input, "manifest.input", "task", "attachments"); err != nil {
		return nil, err
	}
	out := &SnapshotInputManifest{}
	if value, ok := input["task"]; ok {
		text, ok := value.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, errors.New("manifest.input.task must be a non-empty string when present")
		}
		out.Task = text
	}
	if value, ok := input["attachments"]; ok {
		list, ok := value.([]any)
		if !ok || len(list) == 0 {
			return nil, errors.New("manifest.input.attachments must be a non-empty array")
		}
		seen := map[string]bool{}
		for index, item := range list {
			label := fmt.Sprintf("manifest.input.attachments[%d]", index)
			attachment, err := mapping(item, label)
			if err != nil {
				return nil, err
			}
			if err := exactKeys(attachment, label, "id", "mediaType", "data"); err != nil {
				return nil, err
			}
			id, ok := attachment["id"].(string)
			if !ok || !strings.HasPrefix(id, "sha256:") {
				return nil, fmt.Errorf("%s.id must start with sha256:", label)
			}
			mediaType, ok := attachment["mediaType"].(string)
			if !ok || !strings.Contains(mediaType, "/") {
				return nil, fmt.Errorf("%s.mediaType must be a MIME type", label)
			}
			data, ok := attachment["data"].(string)
			if !ok || data == "" {
				return nil, fmt.Errorf("%s.data must be non-empty base64", label)
			}
			if seen[id] {
				return nil, errors.New("manifest.input.attachments must have unique ids")
			}
			seen[id] = true
			out.Attachments = append(out.Attachments, SnapshotInputAttachment{ID: id, MediaType: mediaType, Data: data})
		}
	}
	if out.Task == "" && len(out.Attachments) == 0 {
		return nil, errors.New("manifest.input must declare task or attachments")
	}
	return out, nil
}

// decodeSessionFormatManifest validates the retained-generation block.
func decodeSessionFormatManifest(value any) (*SnapshotSessionFormatManifest, error) {
	format, err := mapping(value, "manifest.sessionFormat")
	if err != nil {
		return nil, err
	}
	if err := exactKeys(format, "manifest.sessionFormat", "version", "coverage"); err != nil {
		return nil, err
	}
	version, ok := nonNegativeInteger(format["version"])
	if !ok {
		return nil, errors.New("manifest.sessionFormat.version must be a non-negative safe integer")
	}
	list, ok := format["coverage"].([]any)
	if !ok || len(list) == 0 {
		return nil, errors.New("manifest.sessionFormat.coverage must be a non-empty array of unique supported coverage names")
	}
	seen := map[string]bool{}
	coverage := make([]SnapshotSessionFormatCoverage, 0, len(list))
	for _, item := range list {
		name, ok := item.(string)
		if !ok || !oneOf(name, CoverageMultiHop, CoveragePackedRow, CoverageRetryFailure,
			CoverageShippedProfile, CoverageAdjacentMigration, CoverageRetiredTools) || seen[name] {
			return nil, errors.New("manifest.sessionFormat.coverage must be a non-empty array of unique supported coverage names")
		}
		seen[name] = true
		coverage = append(coverage, name)
	}
	return &SnapshotSessionFormatManifest{Version: version, Coverage: coverage}, nil
}

// mapping asserts a decoded YAML/JSON mapping.
func mapping(value any, label string) (map[string]any, error) {
	object, ok := value.(map[string]any)
	if !ok || object == nil {
		return nil, fmt.Errorf("%s must be a mapping", label)
	}
	return object, nil
}

// exactKeys rejects unknown members.
func exactKeys(value map[string]any, label string, allowed ...string) error {
	unknown := make([]string, 0)
	for key := range value {
		known := false
		for _, candidate := range allowed {
			if key == candidate {
				known = true
				break
			}
		}
		if !known {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("%s has unknown field(s): %s", label, strings.Join(unknown, ", "))
	}
	return nil
}

// kebabName validates a lower-kebab-case name.
func kebabName(value any, label string) (string, error) {
	text, ok := value.(string)
	if !ok || !namePattern.MatchString(text) {
		return "", fmt.Errorf("%s must be a lower-kebab-case name", label)
	}
	return text, nil
}

// scenarioSource validates a kebab-case name or a corpus-relative path of them.
func scenarioSource(value any, label string) (string, error) {
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s must be a lower-kebab-case name or corpus-relative path", label)
	}
	for _, segment := range strings.Split(text, "/") {
		if !namePattern.MatchString(segment) {
			return "", fmt.Errorf("%s must be a lower-kebab-case name or corpus-relative path", label)
		}
	}
	return text, nil
}

// positiveIndexes validates a list of unique positive integers.
func positiveIndexes(value any, label string) ([]int, error) {
	list, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of unique positive integers", label)
	}
	seen := map[int]bool{}
	out := make([]int, 0, len(list))
	for _, item := range list {
		index, ok := nonNegativeInteger(item)
		if !ok || index < 1 || seen[index] {
			return nil, fmt.Errorf("%s must be an array of unique positive integers", label)
		}
		seen[index] = true
		out = append(out, index)
	}
	return out, nil
}

// nonNegativeInteger reads a non-negative integral number.
func nonNegativeInteger(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		if typed >= 0 {
			return typed, true
		}
	case int64:
		if typed >= 0 {
			return int(typed), true
		}
	case float64:
		if typed >= 0 && typed == float64(int64(typed)) {
			return int(typed), true
		}
	}
	return 0, false
}

// isNumber reports whether value is the given number.
func isNumber(value any, want float64) bool {
	switch typed := value.(type) {
	case int:
		return float64(typed) == want
	case int64:
		return float64(typed) == want
	case float64:
		return typed == want
	}
	return false
}

// oneOf reports whether value is one of candidates.
func oneOf(value string, candidates ...string) bool {
	for _, candidate := range candidates {
		if value == candidate {
			return true
		}
	}
	return false
}
