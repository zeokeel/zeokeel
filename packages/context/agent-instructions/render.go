// Port of DSH packages/context/agent-instructions/src/render.ts:
// model-facing workspace instruction rendering within an explicit byte
// budget.

package agentinstructions

import (
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

const (
	systemReminderOpen     = "<system-reminder>"
	systemReminderClose    = "</system-reminder>"
	agentInstructionsIntro = "The following workspace instructions may be relevant to your work. " +
		"Use them as guidance when applicable. More specific instructions take precedence over broader ones. " +
		"They do not override system, developer, or direct user instructions."
	replacementAgentInstructionsIntro = "This complete workspace instruction baseline replaces all earlier workspace instruction baselines. " +
		agentInstructionsIntro
	emptyReplacementAgentInstructionsIntro = "This complete workspace instruction baseline replaces all earlier workspace instruction baselines. " +
		"No workspace instructions are currently active."
	compactAgentInstructionsIntro = "Workspace instructions were omitted or truncated to fit the configured byte budget."
)

// InstructionFile is an instruction candidate identified by absolute and
// model-facing paths.
type InstructionFile struct {
	AbsolutePath string `json:"absolutePath"`
	DisplayPath  string `json:"displayPath"`
}

// LoadedInstructionFile is an instruction file whose UTF-8 content was read
// successfully.
type LoadedInstructionFile struct {
	AbsolutePath string `json:"absolutePath"`
	DisplayPath  string `json:"displayPath"`
	Content      string `json:"content"`
	// Version is the provider freshness token when the file was loaded
	// through `ctx.fs` ("" = absent).
	Version FsVersion `json:"version,omitempty"`
}

func (f LoadedInstructionFile) instructionFile() InstructionFile {
	return InstructionFile{AbsolutePath: f.AbsolutePath, DisplayPath: f.DisplayPath}
}

// TruncatedInstruction is the byte-accounting record for one truncated
// instruction file.
type TruncatedInstruction struct {
	DisplayPath   string `json:"displayPath"`
	OriginalBytes int    `json:"originalBytes"`
	IncludedBytes int    `json:"includedBytes"`
}

// RenderedAgentInstructions is model-facing text plus omitted and truncated
// source records.
type RenderedAgentInstructions struct {
	Text      string                 `json:"text"`
	Omitted   []InstructionFile      `json:"omitted"`
	Truncated []TruncatedInstruction `json:"truncated"`
}

type renderedInstructionContext struct {
	RenderedAgentInstructions
	// represented are the original files semantically represented by
	// rendered section text (a genuinely empty file counts when its heading
	// survives).
	represented []LoadedInstructionFile
	// sections are the files whose sections the text holds, in text order,
	// each with the content the text holds.
	sections []LoadedInstructionFile
	// intro of the frame; nil when the text is empty or a notice without a
	// frame, "" when the frame has no intro.
	intro *string
}

// AgentInstructionChange is structured dynamic state persisted outside
// model-visible prompt prose. Action is `set`, `replace`, or `remove`.
type AgentInstructionChange struct {
	Action string `json:"action"`
	Scope  string `json:"scope"`
	Path   string `json:"path"`
	// Digest is the SHA-1 of the rendered content ("" = absent).
	Digest string `json:"digest,omitempty"`
}

// Change actions.
const (
	ActionSet     = "set"
	ActionReplace = "replace"
	ActionRemove  = "remove"
)

// ChangeRenderItem is one state transition paired with the content used to
// render it.
type ChangeRenderItem struct {
	Change AgentInstructionChange
	File   LoadedInstructionFile
}

type renderStyle struct {
	intro   string
	section func(file LoadedInstructionFile) string
}

func byteLength(value string) int { return len(value) }

func truncateUtf8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	end := max(0, maxBytes)
	// If the first excluded byte is a UTF-8 continuation byte, the budget cut
	// through that code point. Back up to its lead byte and exclude it too.
	for end > 0 && value[end]&0xc0 == 0x80 {
		end--
	}
	return value[:end]
}

func escapeInstructionFrameBody(body string) string {
	return strings.ReplaceAll(body, systemReminderClose, `<\/system-reminder>`)
}

func sectionText(file LoadedInstructionFile) string {
	return "Instructions from: " + file.DisplayPath + "\n\n" + file.Content
}

// UserGlobalDirectory is the directory component that identifies the
// harness-home user-global instruction scope.
const UserGlobalDirectory = "user-global"

// AgentsGlobalDirectory is the directory component that identifies the
// shared agents-root user-global scope. It is a distinct scope so the
// harness-home file keeps the scope key that earlier sessions recorded,
// while InstructionCandidateGroup still deduplicates the two roots as one
// candidate group.
const AgentsGlobalDirectory = "agents-global"

// UserGlobalDirectories are the ordered user-global scope directories.
var UserGlobalDirectories = []string{UserGlobalDirectory, AgentsGlobalDirectory}

// UserGlobalFile is the file name of the user-global instruction file under
// each user-global root.
const UserGlobalFile = "AGENTS.md"

// ScopeForDisplayPath derives the logical instruction scope from a
// model-facing path: `user-global`, `agents-global`, `.`, or the containing
// project-relative directory.
func ScopeForDisplayPath(displayPath string) string {
	if displayPath == homepaths.DefaultDshHomeDisplay+"/"+UserGlobalFile ||
		displayPath == "$"+homepaths.DshHomeEnv+"/"+UserGlobalFile {
		return UserGlobalDirectory
	}
	if displayPath == homepaths.DefaultAgentsHomeDisplay+"/"+UserGlobalFile ||
		displayPath == "$"+homepaths.AgentsHomeEnv+"/"+UserGlobalFile {
		return AgentsGlobalDirectory
	}
	return filepath.Dir(displayPath)
}

// IsUserGlobalDirectory reports whether a decoded scope directory is one of
// the two user-global roots.
func IsUserGlobalDirectory(directory string) bool {
	return directory == UserGlobalDirectory || directory == AgentsGlobalDirectory
}

// InstructionCandidateGroup is the candidate group of one decoded scope
// directory: both user-global roots share the `user-global` group; every
// project directory forms its own group.
func InstructionCandidateGroup(directory string) string {
	if directory == AgentsGlobalDirectory {
		return UserGlobalDirectory
	}
	return directory
}

// EscapeProjectDisplayPath keeps a project-relative path out of the
// user-global scope namespace: a first component that collides with a
// user-global scope directory gets a leading `.` component.
func EscapeProjectDisplayPath(relativePath string) string {
	first := relativePath
	if index := strings.IndexAny(relativePath, `\/`); index >= 0 {
		first = relativePath[:index]
	}
	if slices.Contains(UserGlobalDirectories, first) {
		return "." + string(filepath.Separator) + relativePath
	}
	return relativePath
}

const scopeSeparator = "\x00"

// CandidateScopeKey composes the reconciliation key for one instruction
// candidate file: the logical directory and the exact candidate file name
// behind a NUL separator.
func CandidateScopeKey(directory, candidateName string) string {
	return directory + scopeSeparator + candidateName
}

// InstructionScopeKey derives the per-candidate scope key for a loaded
// instruction file.
func InstructionScopeKey(displayPath string) string {
	return CandidateScopeKey(ScopeForDisplayPath(displayPath), nodeBasename(displayPath))
}

// nodeBasename is Node `path.basename` ("" stays "").
func nodeBasename(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}

// DecodeScopeKey recovers the directory and candidate name that
// CandidateScopeKey encoded.
func DecodeScopeKey(scope string) (directory, candidateName string) {
	separator := strings.Index(scope, scopeSeparator)
	if separator < 0 {
		return scope, ""
	}
	return scope[:separator], scope[separator+1:]
}

const additionalInstructionsGuidance = "Use them as guidance when relevant; more specific instructions take precedence. " +
	"They do not override system, developer, or direct user instructions."

func additionalSectionText(file LoadedInstructionFile) string {
	scope := ScopeForDisplayPath(file.DisplayPath)
	// A user-global scope directory is an internal reconciliation key, so it
	// must never reach this model-visible sentence.
	applicability := "These instructions apply to work under `" + scope + "`."
	if IsUserGlobalDirectory(scope) {
		applicability = "These user-global instructions apply to all work."
	}
	return strings.Join([]string{
		"Additional instructions from: " + file.DisplayPath,
		"",
		applicability + " " + additionalInstructionsGuidance,
		"",
		file.Content,
	}, "\n")
}

var baselineStyle = renderStyle{intro: agentInstructionsIntro, section: sectionText}

func baselineRenderStyle(files []LoadedInstructionFile, replacePreviousBaseline bool) renderStyle {
	if !replacePreviousBaseline {
		return baselineStyle
	}
	style := baselineStyle
	if len(files) == 0 {
		style.intro = emptyReplacementAgentInstructionsIntro
	} else {
		style.intro = replacementAgentInstructionsIntro
	}
	return style
}

func changedSectionText(item ChangeRenderItem) string {
	change, file := item.Change, item.File
	switch change.Action {
	case ActionSet:
		return additionalSectionText(file)
	case ActionRemove:
		return "Instructions removed: " + change.Path + "\n\nThe previously loaded instructions from this file no longer apply."
	}
	return strings.Join([]string{
		"Updated instructions from: " + change.Path,
		"",
		"This file changed after it was loaded. Use the following content instead of the previously loaded instructions from this file.",
		"",
		file.Content,
	}, "\n")
}

// RenderedInstructionChanges is one bounded reconciliation batch and the
// transitions actually represented by it.
type RenderedInstructionChanges struct {
	Text    string                   `json:"text"`
	Changes []AgentInstructionChange `json:"changes"`
}

// RenderInstructionChanges renders one reconciliation batch and retains
// only transitions that fit. User-global and project transitions are
// budgeted as separate chains, so a batch holding both can exceed maxBytes
// and is at most twice that size.
func RenderInstructionChanges(items []ChangeRenderItem, maxBytes float64) RenderedInstructionChanges {
	byAbsolutePath := make(map[string]ChangeRenderItem, len(items))
	for _, item := range items {
		byAbsolutePath[item.File.AbsolutePath] = item
	}
	style := renderStyle{section: func(file LoadedInstructionFile) string {
		item, ok := byAbsolutePath[file.AbsolutePath]
		if !ok {
			return ""
		}
		item.File = file
		return changedSectionText(item)
	}}
	files := make([]LoadedInstructionFile, len(items))
	for i, item := range items {
		files[i] = item.File
	}
	rendered := renderInstructionChains(files, maxBytes, style)
	represented := map[string]bool{}
	for _, file := range rendered.represented {
		represented[file.AbsolutePath] = true
	}
	changes := []AgentInstructionChange{}
	for _, item := range items {
		if represented[item.File.AbsolutePath] {
			changes = append(changes, item.Change)
		}
	}
	return RenderedInstructionChanges{Text: rendered.Text, Changes: changes}
}

// budgetString is `String(maxBytes)` for the marker.
func budgetString(maxBytes float64) string {
	return jsNumberString(maxBytes)
}

func jsNumberString(value float64) string {
	switch {
	case math.IsNaN(value):
		return "NaN"
	case math.IsInf(value, 1):
		return "Infinity"
	case math.IsInf(value, -1):
		return "-Infinity"
	}
	return jsonNumber(value)
}

func markerText(maxBytes float64, omitted []InstructionFile, truncated []TruncatedInstruction) string {
	if len(omitted) == 0 && len(truncated) == 0 {
		return ""
	}
	var parts []string
	if len(omitted) > 0 {
		paths := make([]string, len(omitted))
		for i, file := range omitted {
			paths[i] = file.DisplayPath
		}
		parts = append(parts, "omitted "+strings.Join(paths, ", "))
	}
	if len(truncated) > 0 {
		items := make([]string, len(truncated))
		for i, item := range truncated {
			items[i] = item.DisplayPath + " from " + strconv.Itoa(item.OriginalBytes) + " to " + strconv.Itoa(item.IncludedBytes) + " bytes"
		}
		parts = append(parts, "truncated "+strings.Join(items, ", "))
	}
	return "Workspace instruction budget " + budgetString(maxBytes) + " bytes: " + strings.Join(parts, "; ")
}

func buildInstructionText(files []LoadedInstructionFile, maxBytes float64, omitted []InstructionFile, truncated []TruncatedInstruction, style renderStyle) string {
	marker := markerText(maxBytes, omitted, truncated)
	blocks := make([]string, 0, len(files)+2)
	for _, block := range append([]string{marker, style.intro}, sectionsOf(files, style)...) {
		if block != "" {
			blocks = append(blocks, block)
		}
	}
	// This producer owns the complete <system-reminder> frame.
	return systemReminderOpen + "\n" + escapeInstructionFrameBody(strings.Join(blocks, "\n\n")) + "\n" + systemReminderClose
}

func sectionsOf(files []LoadedInstructionFile, style renderStyle) []string {
	out := make([]string, len(files))
	for i, file := range files {
		out[i] = style.section(file)
	}
	return out
}

func withTruncatedContent(file LoadedInstructionFile, includedBytes int) LoadedInstructionFile {
	file.Content = truncateUtf8(file.Content, includedBytes)
	return file
}

func truncateToFit(file LoadedInstructionFile, maxBytes float64, omitted []InstructionFile, style renderStyle) LoadedInstructionFile {
	originalBytes := byteLength(file.Content)
	low, high := 0, originalBytes
	best := withTruncatedContent(file, 0)
	for low <= high {
		mid := (low + high) / 2
		candidate := withTruncatedContent(file, mid)
		truncated := []TruncatedInstruction{{DisplayPath: file.DisplayPath, OriginalBytes: originalBytes, IncludedBytes: byteLength(candidate.Content)}}
		text := buildInstructionText([]LoadedInstructionFile{candidate}, maxBytes, omitted, truncated, style)
		if float64(byteLength(text)) <= maxBytes {
			best = candidate
			low = mid + 1
		} else {
			high = mid - 1
		}
	}
	return best
}

func isDisabledBudget(maxBytes float64) bool {
	return maxBytes <= 0 || math.IsNaN(maxBytes) || math.IsInf(maxBytes, 0)
}

func instructionFiles(files []LoadedInstructionFile) []InstructionFile {
	out := make([]InstructionFile, len(files))
	for i, file := range files {
		out[i] = file.instructionFile()
	}
	return out
}

func stringPtr(value string) *string { return &value }

func renderInstructionContext(files []LoadedInstructionFile, maxBytes float64, style renderStyle) renderedInstructionContext {
	if isDisabledBudget(maxBytes) {
		return renderedInstructionContext{RenderedAgentInstructions: RenderedAgentInstructions{Omitted: instructionFiles(files), Truncated: []TruncatedInstruction{}}}
	}
	fits := func(text string) bool { return float64(byteLength(text)) <= maxBytes }

	fullText := buildInstructionText(files, maxBytes, nil, nil, style)
	if fits(fullText) {
		return renderedInstructionContext{
			RenderedAgentInstructions: RenderedAgentInstructions{Text: fullText, Omitted: []InstructionFile{}, Truncated: []TruncatedInstruction{}},
			represented:               files, sections: files, intro: stringPtr(style.intro),
		}
	}

	for start := 1; start < len(files); start++ {
		included := files[start:]
		omitted := instructionFiles(files[:start])
		suffixText := buildInstructionText(included, maxBytes, omitted, nil, style)
		if fits(suffixText) {
			return renderedInstructionContext{
				RenderedAgentInstructions: RenderedAgentInstructions{Text: suffixText, Omitted: omitted, Truncated: []TruncatedInstruction{}},
				represented:               included, sections: included, intro: stringPtr(style.intro),
			}
		}
	}

	if len(files) == 0 {
		return renderedInstructionContext{RenderedAgentInstructions: RenderedAgentInstructions{Omitted: []InstructionFile{}, Truncated: []TruncatedInstruction{}}}
	}
	mostSpecific := files[len(files)-1]
	omitted := instructionFiles(files[:len(files)-1])
	originalBytes := byteLength(mostSpecific.Content)

	compact := style
	compact.intro = compactAgentInstructionsIntro
	for _, candidateStyle := range []renderStyle{style, compact} {
		truncatedFile := truncateToFit(mostSpecific, maxBytes, omitted, candidateStyle)
		includedBytes := byteLength(truncatedFile.Content)
		truncated := []TruncatedInstruction{{DisplayPath: mostSpecific.DisplayPath, OriginalBytes: originalBytes, IncludedBytes: includedBytes}}
		text := buildInstructionText([]LoadedInstructionFile{truncatedFile}, maxBytes, omitted, truncated, candidateStyle)
		if fits(text) {
			represented := []LoadedInstructionFile{}
			if includedBytes > 0 || originalBytes == 0 {
				represented = []LoadedInstructionFile{mostSpecific}
			}
			return renderedInstructionContext{
				RenderedAgentInstructions: RenderedAgentInstructions{Text: text, Omitted: omitted, Truncated: truncated},
				represented:               represented, sections: []LoadedInstructionFile{truncatedFile}, intro: stringPtr(candidateStyle.intro),
			}
		}
	}

	truncated := []TruncatedInstruction{{DisplayPath: mostSpecific.DisplayPath, OriginalBytes: originalBytes, IncludedBytes: 0}}
	compactNotice := escapeInstructionFrameBody(markerText(maxBytes, omitted, truncated))
	heading := withTruncatedContent(mostSpecific, 0)
	compactWithHeading := escapeInstructionFrameBody(compactNotice + "\n\n" + style.section(heading))
	if fits(compactWithHeading) {
		represented := []LoadedInstructionFile{}
		if originalBytes == 0 {
			represented = []LoadedInstructionFile{mostSpecific}
		}
		return renderedInstructionContext{
			RenderedAgentInstructions: RenderedAgentInstructions{Text: compactWithHeading, Omitted: omitted, Truncated: truncated},
			represented:               represented, sections: []LoadedInstructionFile{heading},
		}
	}
	text := compactNotice
	if !fits(compactNotice) {
		text = truncateUtf8(compactNotice, int(maxBytes))
	}
	return renderedInstructionContext{
		RenderedAgentInstructions: RenderedAgentInstructions{Text: text, Omitted: omitted, Truncated: truncated},
		represented:               []LoadedInstructionFile{}, sections: []LoadedInstructionFile{},
	}
}

func isUserGlobalInstruction(displayPath string) bool {
	return IsUserGlobalDirectory(ScopeForDisplayPath(displayPath))
}

// inLoadedOrder reorders records by the loaded order of files.
func inLoadedOrder[T any](files []LoadedInstructionFile, records []T, path func(T) string) []T {
	byPath := make(map[string]T, len(records))
	for _, record := range records {
		byPath[path(record)] = record
	}
	out := []T{}
	for _, file := range files {
		if record, ok := byPath[file.AbsolutePath]; ok {
			out = append(out, record)
		}
	}
	return out
}

// renderInstructionChains renders the user-global chain and the project
// chain under one maxBytes each (see the DSH JSDoc for the full algorithm).
func renderInstructionChains(files []LoadedInstructionFile, maxBytes float64, style renderStyle) renderedInstructionContext {
	whole := renderInstructionContext(files, maxBytes, style)
	var userGlobal, project []LoadedInstructionFile
	userGlobalLast, projectLast := -1, -1
	for i, file := range files {
		if isUserGlobalInstruction(file.DisplayPath) {
			userGlobal = append(userGlobal, file)
			userGlobalLast = i
		} else {
			project = append(project, file)
			projectLast = i
		}
	}
	if isDisabledBudget(maxBytes) || len(userGlobal) == 0 || len(project) == 0 ||
		(len(whole.Omitted) == 0 && len(whole.Truncated) == 0) {
		return whole
	}

	chains := []renderedInstructionContext{
		renderInstructionContext(userGlobal, maxBytes, style),
		renderInstructionContext(project, maxBytes, style),
	}
	var allOmitted []InstructionFile
	var allSections, allRepresented []LoadedInstructionFile
	for _, chain := range chains {
		allOmitted = append(allOmitted, chain.Omitted...)
		allSections = append(allSections, chain.sections...)
		allRepresented = append(allRepresented, chain.represented...)
	}
	omitted := inLoadedOrder(files, allOmitted, func(f InstructionFile) string { return f.AbsolutePath })
	sections := inLoadedOrder(files, allSections, func(f LoadedInstructionFile) string { return f.AbsolutePath })
	represented := inLoadedOrder(files, allRepresented, func(f LoadedInstructionFile) string { return f.AbsolutePath })
	// A chain truncates only its last file, so the chain whose last file
	// loads first lists its truncation first.
	ordered := chains
	if userGlobalLast >= projectLast {
		ordered = []renderedInstructionContext{chains[1], chains[0]}
	}
	truncated := []TruncatedInstruction{}
	for _, chain := range ordered {
		truncated = append(truncated, chain.Truncated...)
	}
	var intros []string
	for _, chain := range chains {
		if chain.intro != nil {
			intros = append(intros, *chain.intro)
		}
	}
	// A chain that kept the full frame decides the intro; otherwise the
	// first surviving (compact) intro applies; otherwise there is none.
	intro := ""
	if slices.Contains(intros, style.intro) {
		intro = style.intro
	} else if len(intros) > 0 {
		intro = intros[0]
	}
	merged := style
	merged.intro = intro
	text := buildInstructionText(sections, maxBytes, omitted, truncated, merged)
	if float64(byteLength(text)) > 2*maxBytes {
		return whole
	}
	return renderedInstructionContext{
		RenderedAgentInstructions: RenderedAgentInstructions{Text: text, Omitted: omitted, Truncated: truncated},
		represented:               represented, sections: sections, intro: stringPtr(intro),
	}
}

// RenderOptions are the per-chain rendering byte budget and whether this
// baseline supersedes a visible predecessor.
type RenderOptions struct {
	MaxBytes                float64
	ReplacePreviousBaseline bool
}

// RenderAgentInstructionSet renders a baseline together with the exact
// source files semantically represented in it.
func RenderAgentInstructionSet(files []LoadedInstructionFile, options RenderOptions) (rendered RenderedAgentInstructions, included []LoadedInstructionFile) {
	style := baselineRenderStyle(files, options.ReplacePreviousBaseline)
	result := renderInstructionChains(files, options.MaxBytes, style)
	return result.RenderedAgentInstructions, result.represented
}

// RenderAgentInstructions renders the baseline instruction chains with
// deterministic precedence budgeting. The user-global and project chains
// are each bounded by MaxBytes, so a baseline holding both is at most twice
// that size.
func RenderAgentInstructions(files []LoadedInstructionFile, options RenderOptions) RenderedAgentInstructions {
	rendered, _ := RenderAgentInstructionSet(files, options)
	return rendered
}
