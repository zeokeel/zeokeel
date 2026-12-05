// Port of DSH packages/fs/tool-fs-search/src/glob.ts.
//
// The model-facing `glob` tool: discover files whose paths match a glob
// pattern, sorted by modification time, through a fixed `rg --files` argv.

package toolfssearch

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/tools"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
	"github.com/zeokeel/zeokeel/packages/spill/spill"
	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// GLOB_MAX_RESULTS is the default cap on paths retained inline by one `glob` call.
const GLOB_MAX_RESULTS = 100

// GLOB_VCS_EXCLUDES are the VCS metadata directory names ripgrep must never
// descend into for a discovery listing.
var GLOB_VCS_EXCLUDES = []string{".git", ".svn", ".hg", ".bzr", ".jj", ".sl"}

// sep is node:path `sep` for the execution platform.
const sep = string(os.PathSeparator)

// GlobToolCaps are the resolved glob-tool caps.
type GlobToolCaps struct {
	SampleOverCapGlobResults bool
	MaxResults               int
	MaxMetaBytes             int
	RawOutputMaxBytes        int
	GraceMs                  int
	StderrMaxBytes           int
	TimeoutMs                int
}

// GlobArgs are the schema-validated `glob` arguments.
type GlobArgs struct {
	Pattern string  `json:"pattern"`
	Path    *string `json:"path,omitempty"`
}

// GlobInput is the validated `glob` input (Path nil = omitted).
type GlobInput struct {
	Pattern string
	Path    *string
}

// ParseGlobArgs validates a non-blank pattern and a non-blank path when given.
func ParseGlobArgs(args GlobArgs) (GlobInput, error) {
	if strings.TrimSpace(args.Pattern) == "" {
		return GlobInput{}, tools.NewToolArgsError([]string{"pattern must be a non-empty string"})
	}
	if args.Path != nil && strings.TrimSpace(*args.Path) == "" {
		return GlobInput{}, tools.NewToolArgsError([]string{"path must be a non-empty string when given"})
	}
	return GlobInput(args), nil
}

var simpleDirectory = regexp.MustCompile(`^[A-Za-z0-9_ .-]+$`)

// BuildGlobCommand builds the fixed `rg --files` argv for one `glob` call.
// Simple directory prefixes prune unrelated subtrees through directory-name
// globs within a fixed 8 KiB argv budget.
func BuildGlobCommand(input GlobInput) []string {
	split := strings.Split(input.Pattern, "/")
	directories := split[:len(split)-1]
	var pruning []string
	if input.Path == nil && len(directories) > 0 && !slices.ContainsFunc(directories, func(part string) bool {
		return !simpleDirectory.MatchString(part) || part == "." || part == ".." || slices.Contains(GLOB_VCS_EXCLUDES, part)
	}) {
		var unique []string
		for _, part := range directories {
			if !slices.Contains(unique, part) {
				unique = append(unique, part)
			}
		}
		// Trailing slashes admit directories only, never files with the same names.
		directoryGlob := "--glob={" + strings.Join(unique, ",") + "}/"
		if len(directoryGlob)+len("--glob=!**")+2 <= 8*1024 {
			pruning = append(pruning, "--glob=!**", directoryGlob)
		}
	}
	parts := []string{"--files"}
	parts = append(parts, pruning...)
	parts = append(parts, "--glob="+input.Pattern, "--sort=modified", "--no-ignore", "--hidden")
	for _, name := range GLOB_VCS_EXCLUDES {
		parts = append(parts, "--glob=!**/"+name, "--glob=!**/"+name+"/**")
	}
	if input.Path != nil {
		parts = append(parts, "--", *input.Path)
	}
	return parts
}

// GlobSample is the inline page of a capped `glob` result, plus how much of
// the complete result's top level it reaches.
type GlobSample struct {
	Items []string `json:"items"`
	Shown int      `json:"shown"`
	Total int      `json:"total"`
}

func relativeToSearchRoot(path, root string) string {
	if root == "." {
		if strings.HasPrefix(path, "."+sep) {
			return path[2:]
		}
		return path
	}
	trimmedRoot := strings.TrimRight(root, sep)
	if trimmedRoot == "" {
		return stripLeadingSeparators(path)
	}
	if path == trimmedRoot {
		return ""
	}
	if strings.HasPrefix(path, trimmedRoot+sep) {
		return path[len(trimmedRoot)+1:]
	}
	return path
}

func stripLeadingSeparators(path string) string {
	return strings.TrimLeft(path, sep)
}

func topLevelSegment(path string) string {
	trimmed := stripLeadingSeparators(path)
	if cut := strings.Index(trimmed, sep); cut >= 0 {
		return trimmed[:cut]
	}
	return trimmed
}

// SampleAcrossTopLevel chooses the inline page of an over-cap result by
// round-robin across the complete result's top-level entries. root is the
// search root in the display-path space of paths ("" = ".").
func SampleAcrossTopLevel(paths []string, maxItems int, root string) GlobSample {
	if root == "" {
		root = "."
	}
	type activeGroup struct {
		key   string
		items *[]string
		index int
	}
	groups := map[string]*[]string{}
	var active []activeGroup
	for _, path := range paths {
		key := topLevelSegment(relativeToSearchRoot(path, root))
		if group, ok := groups[key]; ok {
			*group = append(*group, path)
			continue
		}
		items := []string{path}
		groups[key] = &items
		active = append(active, activeGroup{key: key, items: &items})
	}
	var takenOrder []string
	taken := map[string][]string{}
	count := 0
	for len(active) > 0 && count < maxItems {
		var nextActive []activeGroup
		for _, group := range active {
			if count >= maxItems {
				break
			}
			count++
			if _, ok := taken[group.key]; !ok {
				takenOrder = append(takenOrder, group.key)
			}
			taken[group.key] = append(taken[group.key], (*group.items)[group.index])
			if next := group.index + 1; next < len(*group.items) {
				nextActive = append(nextActive, activeGroup{key: group.key, items: group.items, index: next})
			}
		}
		active = nextActive
	}
	items := make([]string, 0, count)
	for _, key := range takenOrder {
		items = append(items, taken[key]...)
	}
	return GlobSample{Items: items, Shown: len(takenOrder), Total: len(groups)}
}

// FormatGlobOutput formats a capped sampled page and its complete-result
// recovery path.
func FormatGlobOutput(sample GlobSample, seen int, spillRef *spill.SpillRef) string {
	basis := "."
	if sample.Total != seen {
		basis = fmt.Sprintf(", sampled across %d of the %d top-level entries this pattern matched instead of taken in modification-time order.", sample.Shown, sample.Total)
		if sample.Shown < sample.Total {
			basis += " Narrow path to inspect a specific subtree."
		}
	}
	return formatGlobPage(sample.Items, seen, spillRef, basis)
}

func formatGlobPage(items []string, seen int, spillRef *spill.SpillRef, basis string) string {
	body := strings.Join(items, "\n")
	recovery := "The complete result could not be saved; narrow pattern or path to see more."
	if spillRef != nil {
		recovery = fmt.Sprintf("Full sorted result stored at: %s. %s", spillRef.Locator, spillRef.RetrievalHint)
	}
	return fmt.Sprintf("%s\n\n(Showing %d of %d paths%s %s)", body, len(items), seen, basis, recovery)
}

func renderGlobPaths(paths []string, caps GlobToolCaps, root string, spillRef *spill.SpillRef) string {
	if len(paths) == 0 {
		return "No files found"
	}
	// A result that fits is shown whole, untouched.
	if len(paths) <= caps.MaxResults {
		return strings.Join(paths, "\n")
	}
	if !caps.SampleOverCapGlobResults {
		return formatGlobPage(paths[:caps.MaxResults], len(paths), spillRef, ".")
	}
	return FormatGlobOutput(SampleAcrossTopLevel(paths, caps.MaxResults, root), len(paths), spillRef)
}

func globCardPage(paths []string, caps GlobToolCaps, root string) ([]string, bool) {
	if len(paths) <= caps.MaxResults {
		return paths, false
	}
	if !caps.SampleOverCapGlobResults {
		return paths[:caps.MaxResults], true
	}
	return SampleAcrossTopLevel(paths, caps.MaxResults, root).Items, true
}

// PresentGlobCall is the pending-call presentation: a search card titled by
// the pattern (and root).
func PresentGlobCall(args GlobArgs) tools.ToolCallView {
	where := ""
	if args.Path != nil {
		where = " in " + *args.Path
	}
	return tools.GenericCallView{Title: "Glob " + args.Pattern + where, Kind: tools.KindSearch, RawInput: args.Pattern}
}

// PresentGlobResult is the completed-call presentation projected from the
// result's presentationMeta; nil for the generic fallback.
func PresentGlobResult(_ GlobArgs, result tools.ToolResult) tools.ToolResultView {
	if result.IsError {
		return nil
	}
	view, ok := SearchViewFromMeta(result.Meta).(tools.SearchPathsResultView)
	if !ok {
		return nil
	}
	return view
}

// GlobValue is the canonical `glob` value.
type GlobValue struct {
	Root  string   `json:"root"`
	Paths []string `json:"paths"`
}

func applyGlobTool(ctx cordis.Context, service *tools.ToolsService, runtime subprocess.Runtime, workingDirectory WorkingDirectory, caps GlobToolCaps) error {
	overCapDescription := "keeps the first paths"
	if caps.SampleOverCapGlobResults {
		overCapDescription = "is sampled across top-level entries"
	}
	retirement := "The glob tool is no longer available. Its guidance no longer applies."
	tool, err := tools.DefineTool(tools.DefineToolOptions[GlobArgs, GlobValue]{
		Name: "glob",
		Guidance: &tools.ToolGuidance{
			Order:      "TOOL_GLOB",
			Text:       "Use the glob tool — not shell find — to discover files by path pattern.",
			Retirement: &retirement,
		},
		Description: "Find files, not directories, whose paths match a glob pattern, including hidden and ignored files. " +
			fmt.Sprintf("Returns up to %d paths in modification-time order; a larger result %s ", caps.MaxResults, overCapDescription) +
			"and reports where the complete list was saved.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("pattern", tools.ValueSchemaSpec{
				Type:     "string",
				Required: true,
				Description: `Glob pattern to match file paths against (e.g. "**/*.ts", "src/**/*.test.js"). ` +
					`A pattern with no "/" matches the basename at any depth, so "*" and "*.ts" both search the whole tree; include a separator to anchor the depth.`,
			}),
			tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Description: "Directory to search in. Defaults to the session workspace; a relative path resolves against it."}),
		},
		TimeoutMs: float64(caps.TimeoutMs),
		// Path listing records no file observation; over-cap spilling runs in model-ordered post-execute.
		IsConcurrencySafe: func(GlobArgs) bool { return true },
		Output: tools.DefineToolOutput[GlobArgs, GlobValue]{
			Schema: tools.ValueSchemaSpec{
				Type:                 "object",
				AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("root", tools.ValueSchemaSpec{Type: "string", Required: true}),
					tools.Prop("paths", tools.ValueSchemaSpec{Type: "array", Required: true, Items: &tools.ValueSchemaSpec{Type: "string"}}),
				},
			},
			Render: func(_ GlobArgs, value GlobValue) []llm.ContentBlock {
				return []llm.ContentBlock{llm.TextBlock(renderGlobPaths(value.Paths, caps, value.Root, nil))}
			},
			PresentationMeta: func(_ GlobArgs, value GlobValue) any {
				items, truncated := globCardPage(value.Paths, caps, value.Root)
				return GlobSearchMeta(RetainedPage[string]{Items: items, Truncated: truncated, Seen: len(value.Paths)}, caps.MaxMetaBytes)
			},
		},
		Execute: func(args GlobArgs, exec *tools.ToolExecution) (GlobValue, error) {
			input, err := ParseGlobArgs(args)
			if err != nil {
				return GlobValue{}, err
			}
			run, err := RunRipgrep(runtime, workingDirectory, exec, "glob", BuildGlobCommand(input), caps.RawOutputMaxBytes, caps.GraceMs, caps.StderrMaxBytes)
			if err != nil {
				return GlobValue{}, err
			}
			root := "."
			if input.Path != nil {
				root = ToWorkdirRelative(*input.Path, run.Workdir)
			}
			all := []string{}
			if run.NoMatches {
				return GlobValue{Root: root, Paths: all}, nil
			}
			for _, line := range strings.Split(run.Stdout, "\n") {
				if line == "" {
					continue
				}
				all = append(all, ToWorkdirRelative(line, run.Workdir))
			}
			return GlobValue{Root: root, Paths: all}, nil
		},
		PresentCall:   PresentGlobCall,
		PresentResult: PresentGlobResult,
	})
	if err != nil {
		return err
	}
	if _, err := service.Register(ctx, tool); err != nil {
		return err
	}
	_, err = tools.OnPostExecute(ctx, func(_ context.Context, exec *tools.ToolExecution, result tools.ToolExecutionResult, next func() (tools.PostToolDecision, error)) (tools.PostToolDecision, error) {
		decision, err := next()
		if err != nil {
			return decision, err
		}
		raw := acceptedDirectCallValue(tool, exec, result, decision)
		if raw == nil {
			return decision, nil
		}
		var value GlobValue
		if err := json.Unmarshal(raw, &value); err != nil {
			return decision, nil
		}
		if len(value.Paths) <= caps.MaxResults {
			return decision, nil
		}
		spillRef := TrySaveFormattedResult(ctx, exec, "glob-results.txt", strings.Join(value.Paths, "\n"))
		return tools.PostToolDecision{
			Kind:               tools.DecisionAccept,
			Content:            []llm.ContentBlock{llm.TextBlock(renderGlobPaths(value.Paths, caps, value.Root, spillRef))},
			AdditionalContexts: decision.AdditionalContexts,
		}, nil
	})
	return err
}
