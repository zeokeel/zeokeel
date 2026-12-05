// Port of DSH packages/experimental/client-ui-forge/src/diff.ts: unified patch
// parsing into the panel's browser-safe diff model, and the diff and size of an
// untracked file.
//
// DSH parses with jsdiff's `parsePatch`; parsePatch below mirrors jsdiff 9.0.0's
// behaviour for the fields the panel reads (see PARITY.md).

package clientuiforge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ParsedDiffFile is a changed file before its path is classified into a layer.
type ParsedDiffFile = ForgeDiffFile

// NULL_PATH is Git's name for the missing side of an added or deleted file.
const NULL_PATH = "/dev/null"

// BINARY_PROBE_BYTES is how many bytes Git inspects for a NUL byte before it
// calls content binary.
const BINARY_PROBE_BYTES = 8000

// INDEX_LINE matches the blob names of both sides on a Git `index` header line.
var INDEX_LINE = regexp.MustCompile(`(?m)^index ([0-9a-f]+\.\.[0-9a-f]+)`)

// SUBMODULE_LINE matches a header line that carries the file mode of a
// submodule entry.
var SUBMODULE_LINE = regexp.MustCompile(`(?m)^(?:index [0-9a-f]+\.\.[0-9a-f]+ 160000|(?:new|deleted) file mode 160000)$`)

var (
	gitDiffHeaderLine = regexp.MustCompile(`^diff --git `)
	diffHeaderLine    = regexp.MustCompile(`^(?:diff --git |Index:\s|diff(?: -r \w+)+\s)`)
	fileHeaderLine    = regexp.MustCompile(`^(---|\+\+\+)\s`)
	hunkHeaderLine    = regexp.MustCompile(`^@@\s`)
	hunkHeader        = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)
	renameFromLine    = regexp.MustCompile(`^rename from (.*)`)
	renameToLine      = regexp.MustCompile(`^rename to (.*)`)
	copyFromLine      = regexp.MustCompile(`^copy from (.*)`)
	copyToLine        = regexp.MustCompile(`^copy to (.*)`)
	newFileModeLine   = regexp.MustCompile(`^new file mode (\d+)`)
	deletedModeLine   = regexp.MustCompile(`^deleted file mode (\d+)`)
	oldModeLine       = regexp.MustCompile(`^old mode (\d+)`)
	newModeLine       = regexp.MustCompile(`^new mode (\d+)`)
	binaryFilesLine   = regexp.MustCompile(`^Binary files `)
)

// patchFile is one parsed section of a unified patch (jsdiff `ParsedDiff`).
type patchFile struct {
	oldFileName *string
	newFileName *string
	isCreate    bool
	isDelete    bool
	isRename    bool
	isBinary    bool
	oldMode     *string
	newMode     *string
	hunks       []ForgeDiffHunk
}

// ParseDiff parses a Git-style unified patch, as `git diff` or a code host
// prints it, with `a/` and `b/` path prefixes.
func ParseDiff(patch string) ([]ParsedDiffFile, error) {
	parsed, err := parsePatch(patch)
	if err != nil {
		return nil, err
	}
	headers := diffSections(patch)
	files := make([]ParsedDiffFile, 0, len(parsed))
	for index, section := range parsed {
		before := pathOf(section.oldFileName, "a/")
		after := pathOf(section.newFileName, "b/")
		path := before
		if after != nil {
			path = after
		}
		if path == nil {
			continue
		}
		status := DiffModified
		switch {
		case section.isCreate || before == nil:
			status = DiffAdded
		case section.isDelete || after == nil:
			status = DiffDeleted
		case section.isRename:
			status = DiffRenamed
		}
		additions, deletions := 0, 0
		for _, hunk := range section.hunks {
			for _, line := range hunk.Lines {
				if strings.HasPrefix(line, "+") {
					additions++
				} else if strings.HasPrefix(line, "-") {
					deletions++
				}
			}
		}
		var previousPath *string
		if status == DiffRenamed {
			previousPath = before
		}
		hunks := section.hunks
		if hunks == nil {
			hunks = []ForgeDiffHunk{}
		}
		header := ""
		if len(headers) == len(parsed) {
			header = headers[index]
		}
		blobs := ""
		if section.isBinary {
			if match := INDEX_LINE.FindStringSubmatch(header); match != nil {
				blobs = match[1]
			}
		}
		modes := optionalString(section.oldMode) + ".." + optionalString(section.newMode)
		files = append(files, ParsedDiffFile{
			Path: *path, PreviousPath: previousPath, Status: status, Binary: section.isBinary,
			Oversized: false, Untracked: false, Submodule: SUBMODULE_LINE.MatchString(header),
			Additions: additions, Deletions: deletions, Hunks: hunks,
			Digest: changeDigest(*path, previousPath, status, hunks, blobs, modes),
		})
	}
	return files, nil
}

// diffSections splits a patch at the lines that start a Git section.
func diffSections(patch string) []string {
	sections := []string{}
	current := []string{}
	flush := func() {
		if len(current) > 0 {
			sections = append(sections, strings.Join(current, "\n"))
		}
	}
	for _, line := range strings.Split(patch, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			current = []string{line}
			continue
		}
		current = append(current, line)
	}
	flush()
	return sections
}

func optionalString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// changeDigest digests one change: its paths, status, hunks, file modes, and the
// identity of content that hunks do not show.
func changeDigest(
	path string, previousPath *string, status ForgeDiffStatus, hunks []ForgeDiffHunk, content string, modes string,
) string {
	var builder strings.Builder
	builder.WriteByte('[')
	builder.WriteString(jsQuote(path))
	builder.WriteByte(',')
	builder.WriteString(jsQuotePointer(previousPath))
	builder.WriteByte(',')
	builder.WriteString(jsQuote(status))
	builder.WriteString(", ")
	if hunks == nil {
		builder.WriteString("null")
	} else {
		builder.WriteByte('[')
		for index, hunk := range hunks {
			if index > 0 {
				builder.WriteByte(',')
			}
			builder.WriteString(`{"oldStart":`)
			builder.WriteString(strconv.Itoa(hunk.OldStart))
			builder.WriteString(`,"oldLines":`)
			builder.WriteString(strconv.Itoa(hunk.OldLines))
			builder.WriteString(`,"newStart":`)
			builder.WriteString(strconv.Itoa(hunk.NewStart))
			builder.WriteString(`,"newLines":`)
			builder.WriteString(strconv.Itoa(hunk.NewLines))
			builder.WriteString(`,"lines":[`)
			for lineIndex, line := range hunk.Lines {
				if lineIndex > 0 {
					builder.WriteByte(',')
				}
				builder.WriteString(jsQuote(line))
			}
			builder.WriteString(`]}`)
		}
		builder.WriteByte(']')
	}
	builder.WriteByte(',')
	builder.WriteString(jsQuote(content))
	builder.WriteByte(',')
	builder.WriteString(jsQuote(modes))
	builder.WriteByte(']')
	sum := sha256.Sum256([]byte(builder.String()))
	return hex.EncodeToString(sum[:])[:32]
}

// UntrackedFile describes an untracked file as added in full.
func UntrackedFile(path string, content []byte) ParsedDiffFile {
	text, ok := decodeText(content)
	if !ok {
		digest := sha256.Sum256(content)
		return addedFile(path, nil, true, false, hex.EncodeToString(digest[:]))
	}
	if len(text) == 0 {
		return addedFile(path, nil, false, false, "")
	}
	lines := strings.Split(text, "\n")
	ended := lines[len(lines)-1] == ""
	if ended {
		lines = lines[:len(lines)-1]
	}
	body := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		body = append(body, "+"+line)
	}
	if !ended {
		body = append(body, `\ No newline at end of file`)
	}
	hunks := []ForgeDiffHunk{{OldStart: 1, OldLines: 0, NewStart: 1, NewLines: len(lines), Lines: body}}
	return addedFile(path, hunks, false, false, "")
}

// OversizedUntrackedFile describes an untracked file over `maxDiffBytes`.
func OversizedUntrackedFile(path string) ParsedDiffFile {
	return addedFile(path, nil, false, true, "oversized")
}

// addedFile is an untracked file as added, whose digest also covers content.
func addedFile(path string, hunks []ForgeDiffHunk, binary, oversized bool, content string) ParsedDiffFile {
	additions := 0
	if len(hunks) > 0 {
		additions = hunks[0].NewLines
	}
	return ParsedDiffFile{
		Path: path, PreviousPath: nil, Status: DiffAdded, Binary: binary, Oversized: oversized,
		Untracked: true, Submodule: false, Additions: additions, Deletions: 0, Hunks: hunks,
		Digest: changeDigest(path, nil, DiffAdded, hunks, content, ""),
	}
}

// DecodeText decodes file content as text the way Git decides it is not binary:
// no NUL byte among the first 8000 bytes, and valid UTF-8 throughout. It strips a
// leading byte-order mark as TextDecoder does. ok is false for binary content.
func decodeText(content []byte) (string, bool) {
	probe := content
	if len(probe) > BINARY_PROBE_BYTES {
		probe = probe[:BINARY_PROBE_BYTES]
	}
	for _, char := range probe {
		if char == 0 {
			return "", false
		}
	}
	if !utf8.Valid(content) {
		return "", false
	}
	return strings.TrimPrefix(string(content), "\ufeff"), true
}

// ParseNumstat parses `git diff --numstat -z` output, in which a rename prints
// its counts, an empty path, and then the old and new paths as separate fields.
func ParseNumstat(output string) []ForgeChangedFile {
	fields := strings.Split(output, "\x00")
	files := []ForgeChangedFile{}
	skip := 0
	for index, record := range fields {
		if skip > 0 {
			skip--
			continue
		}
		if len(record) == 0 {
			continue
		}
		added, deleted := "", ""
		if parts := strings.SplitN(record, "\t", 3); len(parts) > 0 {
			added = parts[0]
			if len(parts) > 1 {
				deleted = parts[1]
			}
		}
		path := ""
		if len(record) >= len(added)+len(deleted)+2 {
			path = record[len(added)+len(deleted)+2:]
		}
		if len(path) == 0 {
			if index+2 >= len(fields) {
				break
			}
			path = fields[index+2]
			skip = 2
		}
		binary := added == "-"
		additions, deletionsCount := 0, 0
		if !binary {
			additions = parseCount(added)
			deletionsCount = parseCount(deleted)
		}
		files = append(files, ForgeChangedFile{Path: path, Additions: additions, Deletions: deletionsCount, Binary: binary})
	}
	return files
}

func parseCount(text string) int {
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil {
		return 0
	}
	return value
}

func pathOf(name *string, prefix string) *string {
	if name == nil || *name == NULL_PATH {
		return nil
	}
	path := *name
	if strings.HasPrefix(path, prefix) {
		path = path[len(prefix):]
	}
	return &path
}

// parsePatch mirrors jsdiff 9.0.0's parsePatch for the fields the panel reads.
func parsePatch(patch string) ([]patchFile, error) {
	lines := strings.Split(patch, "\n")
	list := []patchFile{}
	position := 0
	for position < len(lines) {
		start := position
		section := patchFile{}
		seenDiffHeader := false
		// Parse diff metadata.
		for position < len(lines) {
			line := lines[position]
			if fileHeaderLine.MatchString(line) || hunkHeaderLine.MatchString(line) {
				break
			}
			if gitDiffHeaderLine.MatchString(line) {
				if seenDiffHeader {
					break
				}
				seenDiffHeader = true
				if oldName, newName := parseGitDiffHeader(line); oldName != nil {
					section.oldFileName, section.newFileName = oldName, newName
				}
				position++
				for position < len(lines) {
					extended := lines[position]
					if fileHeaderLine.MatchString(extended) || hunkHeaderLine.MatchString(extended) || diffHeaderLine.MatchString(extended) {
						break
					}
					if match := renameFromLine.FindStringSubmatch(extended); match != nil {
						value := "a/" + unquoteIfQuoted(match[1])
						section.oldFileName = &value
						section.isRename = true
					}
					if match := renameToLine.FindStringSubmatch(extended); match != nil {
						value := "b/" + unquoteIfQuoted(match[1])
						section.newFileName = &value
						section.isRename = true
					}
					if match := copyFromLine.FindStringSubmatch(extended); match != nil {
						value := "a/" + unquoteIfQuoted(match[1])
						section.oldFileName = &value
					}
					if match := copyToLine.FindStringSubmatch(extended); match != nil {
						value := "b/" + unquoteIfQuoted(match[1])
						section.newFileName = &value
					}
					if match := newFileModeLine.FindStringSubmatch(extended); match != nil {
						section.isCreate = true
						section.newMode = &match[1]
					}
					if match := deletedModeLine.FindStringSubmatch(extended); match != nil {
						section.isDelete = true
						section.oldMode = &match[1]
					}
					if match := oldModeLine.FindStringSubmatch(extended); match != nil {
						section.oldMode = &match[1]
					}
					if match := newModeLine.FindStringSubmatch(extended); match != nil {
						section.newMode = &match[1]
					}
					if binaryFilesLine.MatchString(extended) {
						section.isBinary = true
					}
					position++
				}
				continue
			}
			if diffHeaderLine.MatchString(line) {
				if seenDiffHeader {
					break
				}
				seenDiffHeader = true
			}
			position++
		}
		// Parse the `---` and `+++` file headers.
		parseFileHeader(&section, lines, &position)
		parseFileHeader(&section, lines, &position)
		for position < len(lines) {
			line := lines[position]
			if diffHeaderLine.MatchString(line) || fileHeaderLine.MatchString(line) ||
				strings.HasPrefix(line, "===================================================================") {
				break
			}
			if hunkHeaderLine.MatchString(line) {
				hunk, err := parseHunk(lines, &position)
				if err != nil {
					return nil, err
				}
				section.hunks = append(section.hunks, hunk)
			} else {
				position++
			}
		}
		list = append(list, section)
		if position == start {
			// jsdiff always consumes at least one line per section; keep the loop
			// finite on a patch that matches nothing.
			position++
		}
	}
	return list, nil
}

// parseGitDiffHeader reads the old and new names from a `diff --git` line.
func parseGitDiffHeader(line string) (*string, *string) {
	rest := line[len("diff --git "):]
	if strings.HasPrefix(rest, `"`) {
		oldPath, consumed, ok := parseQuotedFileName(rest)
		if !ok {
			return nil, nil
		}
		afterOld := rest[consumed+1:]
		newName := afterOld
		if strings.HasPrefix(afterOld, `"`) {
			parsed, _, parsedOK := parseQuotedFileName(afterOld)
			if !parsedOK {
				return nil, nil
			}
			newName = parsed
		}
		return &oldPath, &newName
	}
	if quoteIndex := strings.Index(rest, `"`); quoteIndex > 0 {
		oldName := rest[:quoteIndex-1]
		newName, _, ok := parseQuotedFileName(rest[quoteIndex:])
		if !ok {
			return nil, nil
		}
		return &oldName, &newName
	}
	if strings.HasPrefix(rest, "a/") {
		splits := []int{}
		for index := 0; ; {
			found := strings.Index(rest[index+1:], " b/")
			if found < 0 {
				break
			}
			index += found + 1
			splits = append(splits, index)
		}
		if len(splits) > 0 {
			middle := splits[len(splits)/2]
			oldName := rest[:middle]
			newName := rest[middle+1:]
			return &oldName, &newName
		}
	}
	return nil, nil
}

// unquoteIfQuoted unquotes a C-style quoted filename when present.
func unquoteIfQuoted(text string) string {
	if strings.HasPrefix(text, `"`) {
		if parsed, _, ok := parseQuotedFileName(text); ok {
			return parsed
		}
	}
	return text
}

// parseQuotedFileName parses a C-style quoted filename as Git writes it.
func parseQuotedFileName(text string) (string, int, bool) {
	if !strings.HasPrefix(text, `"`) {
		return "", 0, false
	}
	var builder strings.Builder
	index := 1
	for index < len(text) {
		if text[index] == '"' {
			return builder.String(), index + 1, true
		}
		if text[index] == '\\' && index+1 < len(text) {
			index++
			switch text[index] {
			case 'a':
				builder.WriteByte('\a')
			case 'b':
				builder.WriteByte('\b')
			case 'f':
				builder.WriteByte('\f')
			case 'n':
				builder.WriteByte('\n')
			case 'r':
				builder.WriteByte('\r')
			case 't':
				builder.WriteByte('\t')
			case 'v':
				builder.WriteByte('\v')
			case '\\':
				builder.WriteByte('\\')
			case '"':
				builder.WriteByte('"')
			case '0', '1', '2', '3', '4', '5', '6', '7':
				bytes := []byte{}
				value, err := strconv.ParseUint(text[index:index+3], 8, 8)
				if err != nil {
					return "", 0, false
				}
				bytes = append(bytes, byte(value))
				index += 3
				for index+1 < len(text) && text[index] == '\\' && text[index+1] >= '0' && text[index+1] <= '7' {
					if index+3 >= len(text) {
						return "", 0, false
					}
					next, err := strconv.ParseUint(text[index+1:index+4], 8, 8)
					if err != nil {
						return "", 0, false
					}
					bytes = append(bytes, byte(next))
					index += 4
				}
				builder.WriteString(string(bytes))
				continue
			default:
				return "", 0, false
			}
		} else {
			builder.WriteByte(text[index])
		}
		index++
	}
	return "", 0, false
}

// parseFileHeader parses one `---` or `+++` file header, consuming it.
func parseFileHeader(section *patchFile, lines []string, position *int) {
	if *position >= len(lines) {
		return
	}
	match := fileHeaderLine.FindStringSubmatch(lines[*position])
	if match == nil {
		return
	}
	data := strings.SplitN(strings.TrimSpace(lines[*position][3:]), "\t", 2)
	name := data[0]
	if strings.HasPrefix(name, `"`) {
		name = unquoteIfQuoted(name)
	} else {
		name = strings.ReplaceAll(name, `\\`, `\`)
	}
	if match[1] == "---" {
		section.oldFileName = &name
	} else {
		section.newFileName = &name
	}
	*position++
}

// parseHunk parses one hunk, starting at its header line.
func parseHunk(lines []string, position *int) (ForgeDiffHunk, error) {
	headerIndex := *position
	match := hunkHeader.FindStringSubmatch(lines[*position])
	if match == nil {
		return ForgeDiffHunk{}, errors.New("Hunk at line " + strconv.Itoa(headerIndex+1) + " has no header")
	}
	*position++
	oldStart := mustAtoi(match[1])
	oldLines := 1
	if match[2] != "" {
		oldLines = mustAtoi(match[2])
	}
	newStart := mustAtoi(match[3])
	newLines := 1
	if match[4] != "" {
		newLines = mustAtoi(match[4])
	}
	// Unified Diff Format quirk: If the chunk size is 0, the first number is one
	// lower than one would expect.
	if oldLines == 0 {
		oldStart++
	}
	if newLines == 0 {
		newStart++
	}
	hunk := ForgeDiffHunk{OldStart: oldStart, OldLines: oldLines, NewStart: newStart, NewLines: newLines}
	addCount, removeCount := 0, 0
	for *position < len(lines) && (removeCount < oldLines || addCount < newLines ||
		strings.HasPrefix(lines[*position], `\`)) {
		line := lines[*position]
		operation := byte(0)
		if len(line) == 0 && *position != len(lines)-1 {
			operation = ' '
		} else if len(line) > 0 {
			operation = line[0]
		}
		if operation == '+' || operation == '-' || operation == ' ' || operation == '\\' {
			hunk.Lines = append(hunk.Lines, line)
			switch operation {
			case '+':
				addCount++
			case '-':
				removeCount++
			case ' ':
				addCount++
				removeCount++
			}
		} else {
			return ForgeDiffHunk{}, errors.New("Hunk at line " + strconv.Itoa(headerIndex+1) + " contained invalid line " + line)
		}
		*position++
	}
	// Handle the empty block count case.
	if addCount == 0 && hunk.NewLines == 1 {
		hunk.NewLines = 0
	}
	if removeCount == 0 && hunk.OldLines == 1 {
		hunk.OldLines = 0
	}
	if addCount != hunk.NewLines {
		return ForgeDiffHunk{}, errors.New("Added line count did not match for hunk at line " + strconv.Itoa(headerIndex+1))
	}
	if removeCount != hunk.OldLines {
		return ForgeDiffHunk{}, errors.New("Removed line count did not match for hunk at line " + strconv.Itoa(headerIndex+1))
	}
	if hunk.Lines == nil {
		hunk.Lines = []string{}
	}
	return hunk, nil
}

func mustAtoi(text string) int {
	value, _ := strconv.Atoi(text)
	return value
}

// jsQuote writes a JavaScript string literal as JSON.stringify would.
func jsQuote(text string) string {
	var builder strings.Builder
	builder.WriteByte('"')
	for _, char := range text {
		switch char {
		case '"':
			builder.WriteString(`\"`)
		case '\\':
			builder.WriteString(`\\`)
		case '\b':
			builder.WriteString(`\b`)
		case '\f':
			builder.WriteString(`\f`)
		case '\n':
			builder.WriteString(`\n`)
		case '\r':
			builder.WriteString(`\r`)
		case '\t':
			builder.WriteString(`\t`)
		default:
			if char < 0x20 {
				builder.WriteString(`\u`)
				const digits = "0123456789abcdef"
				builder.WriteByte(digits[(char>>12)&0xf])
				builder.WriteByte(digits[(char>>8)&0xf])
				builder.WriteByte(digits[(char>>4)&0xf])
				builder.WriteByte(digits[char&0xf])
			} else {
				builder.WriteRune(char)
			}
		}
	}
	builder.WriteByte('"')
	return builder.String()
}

// jsQuotePointer writes null for an absent string, as JSON.stringify does.
func jsQuotePointer(text *string) string {
	if text == nil {
		return "null"
	}
	return jsQuote(*text)
}
