// Port of DSH packages/context/agent-instructions/src/config.ts:
// configuration normalization for workspace instruction discovery and
// rendering.

package agentinstructions

import (
	"bytes"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"

	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/cosmokit"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// DefaultMaxSourceBytes is the default per-file UTF-8 read cap.
const DefaultMaxSourceBytes = 1_048_576

var (
	defaultProjectRootMarkers             = []string{".git"}
	defaultInstructionFileCandidates      = []string{"AGENTS.md", "CLAUDE.md"}
	defaultLocalInstructionFileCandidates = []string{"AGENTS.local.md", "CLAUDE.local.md"}
)

func stringsAny(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

// Config is the DSH `Config` Schemastery schema.
var Config = schemastery.Object(
	schemastery.Field("projectRootMarkers", schemastery.Array(schemastery.String()).Default(stringsAny(defaultProjectRootMarkers))),
	schemastery.Field("maxBytes", schemastery.Number().Required()),
	schemastery.Field("maxSourceBytes", schemastery.Number().Step(1).Min(1).Default(DefaultMaxSourceBytes)),
	schemastery.Field("instructionFileCandidates", schemastery.Array(schemastery.String()).Default(stringsAny(defaultInstructionFileCandidates))),
	schemastery.Field("localInstructionFileCandidates", schemastery.Array(schemastery.String()).Default(stringsAny(defaultLocalInstructionFileCandidates))),
)

// PluginConfig is the user-facing workspace instruction loader configuration.
// A nil slice is DSH `undefined` (the default applies); an empty slice is an
// explicit empty list.
type PluginConfig struct {
	// ProjectRootMarkers are directory entries that identify the project root
	// while walking upward from the current working directory.
	ProjectRootMarkers []string `json:"projectRootMarkers"`
	// MaxBytes is the UTF-8 byte cap for each instruction chain
	// (user-global, project) within one rendered baseline or dynamic batch,
	// so a baseline or batch holding both chains is at most twice this size;
	// non-positive or non-finite disables loading.
	MaxBytes float64 `json:"maxBytes"`
	// MaxSourceBytes is the maximum UTF-8 bytes read from one instruction
	// file; larger files are ignored. Nil means DefaultMaxSourceBytes.
	MaxSourceBytes *float64 `json:"maxSourceBytes"`
	// InstructionFileCandidates are ordered same-directory project
	// candidates; every existing file loads, with per-directory
	// trimmed-content duplicates collapsed to the earliest candidate.
	InstructionFileCandidates []string `json:"instructionFileCandidates"`
	// LocalInstructionFileCandidates are ordered same-directory local-overlay
	// candidates loaded after the base files under the same per-directory
	// trimmed-content dedup; empty disables the overlay.
	LocalInstructionFileCandidates []string `json:"localInstructionFileCandidates"`
}

// ResolvedDiscoveryConfig is the normalized instruction discovery
// configuration.
type ResolvedDiscoveryConfig struct {
	DshHome                        string
	AgentsHome                     string
	ProjectRootMarkers             []string
	InstructionFileCandidates      []string
	LocalInstructionFileCandidates []string
}

// ResolvedConfig is the normalized configuration used by discovery and
// reconciliation.
type ResolvedConfig struct {
	ResolvedDiscoveryConfig
	MaxBytes       float64
	MaxSourceBytes float64
}

// DiscoveryOptions are the optional discovery controls plus the
// already-resolved homes ("" = resolve from the process environment).
type DiscoveryOptions struct {
	DshHome                        string
	AgentsHome                     string
	ProjectRootMarkers             []string
	InstructionFileCandidates      []string
	LocalInstructionFileCandidates []string
}

// WorkspaceBaselineIdentity identifies the discovery, precedence, and budget
// semantics of one baseline: the stable serialized identity used for
// compatibility checks on resume (DSH `JSON.stringify` of the same object).
func WorkspaceBaselineIdentity(config ResolvedConfig, cwd, projectRoot string) string {
	var buf bytes.Buffer
	buf.WriteString(`{"projectRoot":`)
	writeJSONString(&buf, nodeRelative(cwd, projectRoot))
	buf.WriteString(`,"projectRootMarkers":`)
	writeJSONStrings(&buf, config.ProjectRootMarkers)
	buf.WriteString(`,"maxBytes":`)
	buf.WriteString(jsonNumber(config.MaxBytes))
	buf.WriteString(`,"maxSourceBytes":`)
	buf.WriteString(jsonNumber(config.MaxSourceBytes))
	buf.WriteString(`,"instructionFileCandidates":`)
	writeJSONStrings(&buf, config.InstructionFileCandidates)
	buf.WriteString(`,"localInstructionFileCandidates":`)
	writeJSONStrings(&buf, config.LocalInstructionFileCandidates)
	buf.WriteByte('}')
	return buf.String()
}

// jsonNumber is `JSON.stringify` of a number: non-finite values are `null`.
func jsonNumber(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "null"
	}
	return cosmokit.NumberToString(value)
}

func writeJSONString(buf *bytes.Buffer, value string) {
	encoder := json.NewEncoder(buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	buf.Truncate(buf.Len() - 1)
}

func writeJSONStrings(buf *bytes.Buffer, values []string) {
	buf.WriteByte('[')
	for i, value := range values {
		if i > 0 {
			buf.WriteByte(',')
		}
		writeJSONString(buf, value)
	}
	buf.WriteByte(']')
}

// ResolveConfig resolves row defaults, the process harness home, and valid
// same-directory candidates. Undeclared row fields cannot override the
// process home.
func ResolveConfig(config PluginConfig) ResolvedConfig {
	maxSourceBytes := float64(DefaultMaxSourceBytes)
	if config.MaxSourceBytes != nil {
		maxSourceBytes = *config.MaxSourceBytes
	}
	return ResolvedConfig{
		ResolvedDiscoveryConfig: ResolveDiscoveryConfig(DiscoveryOptions{
			ProjectRootMarkers:             config.ProjectRootMarkers,
			InstructionFileCandidates:      config.InstructionFileCandidates,
			LocalInstructionFileCandidates: config.LocalInstructionFileCandidates,
		}),
		MaxBytes:       config.MaxBytes,
		MaxSourceBytes: maxSourceBytes,
	}
}

// ResolveDiscoveryConfig resolves the subset of configuration used before
// instruction content is rendered. The harness home comes from the process
// environment through homepaths.ResolveDshHome; an owner that already
// resolved the homes passes them, and they are normalized here so discovery
// and reconciliation use the same values.
func ResolveDiscoveryConfig(config DiscoveryOptions) ResolvedDiscoveryConfig {
	markers := config.ProjectRootMarkers
	if markers == nil {
		markers = append([]string{}, defaultProjectRootMarkers...)
	}
	return ResolvedDiscoveryConfig{
		DshHome:                        homepaths.ResolveDshHome(config.DshHome, nil),
		AgentsHome:                     homepaths.ResolveAgentsHome(config.AgentsHome, nil),
		ProjectRootMarkers:             markers,
		InstructionFileCandidates:      resolveInstructionFileCandidates(config.InstructionFileCandidates, defaultInstructionFileCandidates),
		LocalInstructionFileCandidates: resolveInstructionFileCandidates(config.LocalInstructionFileCandidates, defaultLocalInstructionFileCandidates),
	}
}

func resolveInstructionFileCandidates(candidates, fallback []string) []string {
	if candidates == nil {
		candidates = fallback
	}
	out := []string{}
	for _, candidate := range candidates {
		if candidate == "" || candidate == "." || candidate == ".." || strings.ContainsAny(candidate, `\/`) {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

// nodeResolve is Node `path.resolve(path)`.
func nodeResolve(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return abs
}

// nodeRelative is Node `path.relative(from, to)`: "" for the same path.
func nodeRelative(from, to string) string {
	from, to = nodeResolve(from), nodeResolve(to)
	if from == to {
		return ""
	}
	rel, err := filepath.Rel(from, to)
	if err != nil {
		return to
	}
	if rel == "." {
		return ""
	}
	return rel
}
