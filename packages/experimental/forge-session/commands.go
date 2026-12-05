// Port of DSH packages/experimental/forge-session/src/commands.ts.
//
// Recognition of shell commands and output that bind change requests to a
// Session, by the registered command rules.

package forgesession

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"
)

// PushedRef is one branch a `git push` output reported as updated.
type PushedRef struct {
	// Remote is the remote as `git push` printed it after `To`.
	Remote string
	// Branch is the branch name on the remote.
	Branch string
}

// NamedChangeRequest is one change request a command names: its URL, or the
// command line of its lookup.
type NamedChangeRequest struct {
	// URL is set when the command names its host.
	URL *string
	// Lookup is the command line of the rule's lookup for a standalone command
	// that names the change request without its host.
	Lookup *string
	// Rule is the id of the rule that selected the change request.
	Rule string
	// Kind says whether the command is a reference command or an API request.
	Kind CommandKind
}

// CommandRules are the registered command rules, compiled once per rule set.
type CommandRules struct {
	// Version is the `forgeChangeRequests` projection's state version for this
	// rule set.
	Version int64
	// Hint matches the raw arguments of a shell call that may name a rule's
	// executable or `git push`.
	Hint *regexp.Regexp
	// Evidence classifies the binding evidence a command can carry.
	Evidence func(command string) *CommandEvidence
	// Named finds the change requests the literal simple commands of a command
	// name through a rule's Select.
	Named func(command string) []NamedChangeRequest
	// Printed finds the change request URLs a result prints for its evidence.
	Printed func(text string, evidence CommandEvidence) []string
	// LookupURL reports whether text, a lookup's whole output, is one change
	// request URL of rule `rule`.
	LookupURL func(text, rule string) *string
}

// FORGE_CHANGE_REQUESTS_VERSION is the base of the projection's state version;
// raise it when this package's own folding changes.
const FORGE_CHANGE_REQUESTS_VERSION = 5

// neverMatch is a RE2 expression that matches no input (DSH `(?!)`).
const neverMatch = `[^\s\S]`

var (
	pushCommand  = regexp.MustCompile(`\bgit(?:\s+(?:-[Cc]\s+\S+|--[\w-]+(?:=\S+)?))*\s+push\b`)
	pushTarget   = regexp.MustCompile(`^To (\S+)$`)
	pushRef      = regexp.MustCompile(`^ [ +*=] (\[[^\]]+\]|\S+) +\S+ -> (\S+)(?: \(.*\))?$`)
	executableRe = regexp.MustCompile(`^[A-Za-z\d][\w.-]*$`)
	subcommandRe = regexp.MustCompile(`^[a-z][a-z\d-]*$`)
	memberRe     = regexp.MustCompile(`^[A-Za-z_][\w-]*$`)
	optionRe     = regexp.MustCompile(`^(?:-[A-Za-z\d]|--[A-Za-z\d][\w-]*)$`)
)

// compiledRule is one rule with the patterns compiled from its declaration.
type compiledRule struct {
	rule      *ForgeCommandRule
	create    *regexp.Regexp
	reference *regexp.Regexp
	// page matches a page URL anywhere in text.
	page *regexp.Regexp
	// line matches a page URL alone on a line, optionally after a `url:` label.
	line *regexp.Regexp
	// member matches a JSON member holding a page URL, nil without members.
	member *regexp.Regexp
	groups []compiledGroup
}

// compiledGroup is one subcommand group with its options as sets.
type compiledGroup struct {
	kind        CommandKind
	subcommands [][]string
	values      map[string]bool
	flags       map[string]bool
}

// validateRule checks one rule's declaration before it joins a rule set.
func validateRule(rule *ForgeCommandRule) error {
	name := jsonString(rule.ID)
	if strings.TrimSpace(rule.ID) == "" {
		return fmt.Errorf("forge-session: a command rule needs an id")
	}
	if rule.Version <= 0 {
		return fmt.Errorf("forge-session: command rule %s needs a positive integer version", name)
	}
	if !executableRe.MatchString(rule.Executable) {
		return fmt.Errorf("forge-session: command rule %s names an invalid executable %s", name, jsonString(rule.Executable))
	}
	groups := []ForgeCommandGroup{rule.References, rule.APIRequests}
	sequences := [][]string{}
	sequences = append(sequences, rule.Creates...)
	for _, group := range groups {
		sequences = append(sequences, group.Subcommands...)
	}
	for _, sequence := range sequences {
		valid := len(sequence) > 0
		for _, word := range sequence {
			if !subcommandRe.MatchString(word) {
				valid = false
			}
		}
		if !valid {
			return fmt.Errorf("forge-session: command rule %s names an invalid subcommand %s", name, jsonStringArray(sequence))
		}
	}
	if len(rule.Creates)+len(rule.References.Subcommands)+len(rule.APIRequests.Subcommands) == 0 {
		return fmt.Errorf("forge-session: command rule %s names no subcommand", name)
	}
	for _, member := range rule.URLMembers {
		if !memberRe.MatchString(member) {
			return fmt.Errorf("forge-session: command rule %s names an invalid JSON member %s", name, jsonString(member))
		}
	}
	for _, group := range groups {
		for _, option := range append(append([]string{}, group.ValueOptions...), group.FlagOptions...) {
			if !optionRe.MatchString(option) {
				return fmt.Errorf("forge-session: command rule %s names an invalid option %s", name, jsonString(option))
			}
			if contains(group.ValueOptions, option) && contains(group.FlagOptions, option) {
				return fmt.Errorf("forge-session: command rule %s lists option %s as both a value option and a flag", name, option)
			}
		}
	}
	if _, err := regexp.Compile(rule.ChangeRequestPath); err != nil {
		return fmt.Errorf("forge-session: command rule %s has an invalid changeRequestPath: %w", name, err)
	}
	return nil
}

// compileRules compiles a rule set, which callers have validated.
// CompileRules compiles a declared rule set into the recognition functions the
// projection uses. DSH's tests import `compileRules` from the package source;
// Go has no cross-package access to an unexported function, so providers'
// behavior tests use this exported form of the same function.
func CompileRules(rules []*ForgeCommandRule) CommandRules { return compileRules(rules) }

func compileRules(rules []*ForgeCommandRule) CommandRules {
	compiled := make([]*compiledRule, 0, len(rules))
	for _, rule := range rules {
		compiled = append(compiled, compileRule(rule))
	}
	byExecutable := map[string]*compiledRule{}
	executables := make([]string, 0, len(compiled))
	for _, entry := range compiled {
		byExecutable[entry.rule.Executable] = entry
		executables = append(executables, escapeRegex(entry.rule.Executable))
	}
	// RE2 has no lookahead: the trailing boundary consumes one character, which
	// only this predicate needs.
	namedPattern := neverMatch
	if len(executables) > 0 {
		namedPattern = `(?:^|[^\w.-])(?:` + strings.Join(executables, "|") + `)(?:[^\w.-]|$)`
	}
	named := regexp.MustCompile(namedPattern)
	ids := make([]string, 0, len(rules))
	for _, rule := range rules {
		ids = append(ids, rule.ID+"@"+itoa(rule.Version))
	}
	sort.Strings(ids)

	matching := func(command string, pattern func(*compiledRule) *regexp.Regexp) []string {
		ids := []string{}
		for _, entry := range compiled {
			if pattern(entry).MatchString(command) {
				ids = append(ids, entry.rule.ID)
			}
		}
		return ids
	}
	selections := func(command string) []NamedChangeRequest {
		selected := []NamedChangeRequest{}
		for _, simple := range simpleCommands(command, named) {
			entry, ok := byExecutable[simple.Executable]
			if !ok {
				continue
			}
			environment := map[string]string{}
			for _, assignment := range simple.Assignments {
				key, value, _ := strings.Cut(assignment, "=")
				environment[key] = value
			}
			args := argumentsOf(simple.Words, entry)
			if args == nil {
				continue
			}
			choice := entry.rule.Select(*args, environment)
			if choice == nil {
				continue
			}
			named := NamedChangeRequest{Rule: entry.rule.ID, Kind: args.Kind}
			if choice.URL != nil {
				named.URL = choice.URL
				selected = append(selected, named)
				continue
			}
			if simple.Standalone {
				lookup := quoteWords(append(append([]string{"env"}, simple.Assignments...), choice.Lookup...))
				named.Lookup = &lookup
			}
			selected = append(selected, named)
		}
		return selected
	}
	return CommandRules{
		Version: int64(FORGE_CHANGE_REQUESTS_VERSION)<<32 + int64(fnv32(strings.Join(ids, ","))),
		Hint:    regexp.MustCompile(strings.Join(append(append([]string{}, executables...), "push"), "|")),
		Evidence: func(command string) *CommandEvidence {
			creates := matching(command, func(entry *compiledRule) *regexp.Regexp { return entry.create })
			selected := selections(command)
			// An API request binds the change request its words name; its
			// output, which can list many, is not read.
			references := matching(command, func(entry *compiledRule) *regexp.Regexp { return entry.reference })
			for _, entry := range selected {
				if entry.Kind == KindReference {
					references = append(references, entry.Rule)
				}
			}
			pushes := pushCommand.MatchString(command)
			if len(creates) == 0 && len(references) == 0 && len(selected) == 0 && !pushes {
				return nil
			}
			evidence := &CommandEvidence{Pushes: pushes}
			if len(creates) > 0 {
				created := OriginCreated
				evidence.URLs = &created
			} else if len(references) > 0 || len(selected) > 0 {
				referenced := OriginReferenced
				evidence.URLs = &referenced
			}
			named := []string{}
			for _, entry := range selected {
				if entry.URL != nil {
					named = append(named, *entry.URL)
				}
			}
			evidence.Named = distinct(named)
			evidence.Rules = distinct(append(creates, references...))
			return evidence
		},
		Named: selections,
		Printed: func(text string, evidence CommandEvidence) []string {
			entries := []*compiledRule{}
			for _, entry := range compiled {
				if contains(evidence.Rules, entry.rule.ID) {
					entries = append(entries, entry)
				}
			}
			if evidence.URLs != nil && *evidence.URLs == OriginCreated {
				return pageURLs(text, entries)
			}
			return ownURLs(text, entries)
		},
		LookupURL: func(text, rule string) *string {
			for _, entry := range compiled {
				if entry.rule.ID != rule {
					continue
				}
				if match := entry.line.FindStringSubmatch(strings.TrimSpace(text)); match != nil {
					url := match[1]
					return &url
				}
			}
			return nil
		},
	}
}

// compileRule compiles one rule's declaration.
func compileRule(rule *ForgeCommandRule) *compiledRule {
	subcommands := func(sequences [][]string) *regexp.Regexp {
		if len(sequences) == 0 {
			return regexp.MustCompile(neverMatch)
		}
		joined := make([]string, 0, len(sequences))
		for _, words := range sequences {
			joined = append(joined, strings.Join(words, `\s+`))
		}
		return regexp.MustCompile(`(?:^|[^\w.-])` + escapeRegex(rule.Executable) + `\s+(?:` + strings.Join(joined, "|") + `)\b`)
	}
	page := `https?:\/\/[^\s"'<>]+?(?:` + rule.ChangeRequestPath + `)`
	entry := &compiledRule{
		rule:      rule,
		create:    subcommands(rule.Creates),
		reference: subcommands(rule.References.Subcommands),
		page:      regexp.MustCompile(`\b` + page),
		line:      regexp.MustCompile(`^(?:url:\s+)?(` + page + `)\/?$`),
		groups:    []compiledGroup{groupOf(KindReference, rule.References), groupOf(KindAPIRequest, rule.APIRequests)},
	}
	if len(rule.URLMembers) > 0 {
		members := make([]string, 0, len(rule.URLMembers))
		for _, member := range rule.URLMembers {
			members = append(members, escapeRegex(member))
		}
		entry.member = regexp.MustCompile(`"(?:` + strings.Join(members, "|") + `)"\s*:\s*"(` + page + `)\/?"`)
	}
	return entry
}

func groupOf(kind CommandKind, group ForgeCommandGroup) compiledGroup {
	values := map[string]bool{}
	for _, option := range group.ValueOptions {
		values[option] = true
	}
	flags := map[string]bool{}
	for _, option := range group.FlagOptions {
		flags[option] = true
	}
	return compiledGroup{kind: kind, subcommands: group.Subcommands, values: values, flags: flags}
}

// argumentsOf parses the words after a rule's executable against each of its
// groups in turn, returning the first parse that runs one of the group's
// subcommands with only the group's options.
func argumentsOf(words []string, entry *compiledRule) *ForgeCommandArguments {
	for _, group := range entry.groups {
		if parsed, ok := parsedIn(words, group); ok {
			return parsed
		}
	}
	return nil
}

func parsedIn(words []string, group compiledGroup) (*ForgeCommandArguments, bool) {
	positional := []string{}
	values := [][2]string{}
	pending := ""
	hasPending := false
	for _, word := range words {
		switch {
		case hasPending:
			values = append(values, [2]string{pending, word})
			pending, hasPending = "", false
		case !strings.HasPrefix(word, "-") || word == "-":
			positional = append(positional, word)
		default:
			split := strings.Index(word, "=")
			option := word
			if split >= 0 {
				option = word[:split]
			}
			if group.values[option] {
				if split < 0 {
					pending, hasPending = option, true
				} else {
					values = append(values, [2]string{option, word[split+1:]})
				}
			} else if !strings.HasPrefix(word, "--") && len(word) >= 2 && group.values[word[:2]] {
				values = append(values, [2]string{word[:2], word[2:]})
			} else if !group.flags[option] {
				return nil, false
			}
		}
	}
	if hasPending {
		return nil, false
	}
	for _, sequence := range group.subcommands {
		if len(positional) < len(sequence) {
			continue
		}
		matches := true
		for index, word := range sequence {
			if positional[index] != word {
				matches = false
				break
			}
		}
		if !matches {
			continue
		}
		return &ForgeCommandArguments{
			Kind:       group.kind,
			Subcommand: sequence,
			Operands:   positional[len(sequence):],
			Values:     values,
		}, true
	}
	return nil, false
}

// pageURLs are the distinct page URLs of the rules anywhere in text, in order
// of first appearance.
func pageURLs(text string, entries []*compiledRule) []string {
	urls := []string{}
	for _, entry := range entries {
		matches := entry.page.FindAllStringIndex(text, -1)
		for _, span := range matches {
			// DSH's `(?![\w-])` lookahead: a URL that runs into a word
			// character is a different page and yields no match.
			if span[1] < len(text) && isWordOrDash(text[span[1]]) {
				continue
			}
			urls = append(urls, text[span[0]:span[1]])
		}
	}
	return distinct(urls)
}

// ownURLs are the URLs a reference command prints for the change request it
// acts on: a `url:` field or a URL alone on a line before the `--` line that
// starts a description, and the rules' JSON URL members.
func ownURLs(text string, entries []*compiledRule) []string {
	urls := []string{}
	for _, line := range splitLines(text) {
		if line == "--" {
			break
		}
		trimmed := strings.TrimSpace(line)
		for _, entry := range entries {
			if match := entry.line.FindStringSubmatch(trimmed); match != nil {
				urls = append(urls, match[1])
			}
		}
	}
	for _, entry := range entries {
		if entry.member == nil {
			continue
		}
		for _, match := range entry.member.FindAllStringSubmatch(text, -1) {
			urls = append(urls, match[1])
		}
	}
	return distinct(urls)
}

// commandOf reads the command string of a `bash` or `pwsh` tool call from its
// raw arguments JSON.
func commandOf(argumentsJSON string) *string {
	var parsed any
	if err := json.Unmarshal([]byte(argumentsJSON), &parsed); err != nil {
		return nil
	}
	return commandIn(parsed)
}

// commandIn reads the command string of parsed `bash` or `pwsh` arguments.
func commandIn(args any) *string {
	object, ok := args.(map[string]any)
	if !ok {
		return nil
	}
	command, ok := object["command"].(string)
	if !ok {
		return nil
	}
	return &command
}

// pushedBranches finds branches that `git push` output reports as created,
// updated, forced, or already up to date. Each ref line belongs to the nearest
// preceding `To <remote>` line.
func pushedBranches(text string) []PushedRef {
	pushed := []PushedRef{}
	remote := ""
	hasRemote := false
	for _, line := range splitLines(text) {
		if match := pushTarget.FindStringSubmatch(line); match != nil {
			remote, hasRemote = match[1], true
			continue
		}
		match := pushRef.FindStringSubmatch(line)
		if !hasRemote || match == nil {
			continue
		}
		summary, destination := match[1], match[2]
		if summary == "[new tag]" {
			continue
		}
		branch := destination
		if strings.HasPrefix(destination, "refs/heads/") {
			branch = destination[len("refs/heads/"):]
		}
		if strings.HasPrefix(branch, "refs/") {
			continue
		}
		duplicate := false
		for _, entry := range pushed {
			if entry.Remote == remote && entry.Branch == branch {
				duplicate = true
				break
			}
		}
		if !duplicate {
			pushed = append(pushed, PushedRef{Remote: remote, Branch: branch})
		}
	}
	return pushed
}

// sameChangeRequestURL compares two change request URLs ignoring scheme, letter
// case, query, fragment, and trailing slashes.
func sameChangeRequestURL(left, right string) bool {
	return urlIdentity(left) == urlIdentity(right)
}

var schemePrefix = regexp.MustCompile(`(?i)^https?://`)

func urlIdentity(url string) string {
	trimmed := schemePrefix.ReplaceAllString(url, "")
	if index := strings.IndexAny(trimmed, "?#"); index >= 0 {
		trimmed = trimmed[:index]
	}
	trimmed = strings.TrimRight(trimmed, "/")
	return strings.ToLower(trimmed)
}

// jsonStringArray is `JSON.stringify(value)` for a string list.
func jsonStringArray(values []string) string {
	encoded, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

// jsonString is `JSON.stringify(value)` for a string.
func jsonString(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}

// quoteWords is `shell-quote`'s default export: one space-separated line with
// each word quoted the way that library quotes it (single quotes for words
// with whitespace or backslashes, double quotes for words with double quotes,
// and a backslash before every shell-special character otherwise).
func quoteWords(words []string) string {
	quoted := make([]string, 0, len(words))
	for _, word := range words {
		quoted = append(quoted, quoteWord(word))
	}
	return strings.Join(quoted, " ")
}

// quoteWord is shell-quote's `quote` for one word.
func quoteWord(word string) string {
	if word == "" {
		return "''"
	}
	hasSingleQuote := strings.Contains(word, "'")
	if hasSingleQuote && strings.Contains(word, "!") {
		return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'"
	}
	if !hasSingleQuote && shellNeedsSingleQuotes(word) {
		return "'" + word + "'"
	}
	if shellNeedsDoubleQuotes(word) {
		return "\"" + shellDoubleEscape.ReplaceAllString(word, "\\$1") + "\""
	}
	return shellSpecialEscape.ReplaceAllString(word, "$1\\$2")
}

// shellNeedsSingleQuotes reports whether shell-quote single-quotes a word.
func shellNeedsSingleQuotes(word string) bool {
	return strings.ContainsAny(word, "\"\\ \t\n\r\f\v")
}

// shellNeedsDoubleQuotes reports whether shell-quote double-quotes a word.
func shellNeedsDoubleQuotes(word string) bool {
	return strings.ContainsAny(word, "\"' \t\n\r\f\v")
}

var (
	// shellDoubleEscape escapes the characters shell-quote escapes inside
	// double quotes.
	shellDoubleEscape = regexp.MustCompile("([\"\\\\$`])")
	// shellSpecialEscape prefixes every shell-special character with a
	// backslash, keeping a Windows drive prefix unescaped.
	shellSpecialEscape = regexp.MustCompile("([A-Za-z]:)?([#!\"$&'()*,:;<=>?@\\[\\\\\\]^`{|}~])")
)

// escapeRegex escapes a literal for RE2.
func escapeRegex(text string) string {
	var builder strings.Builder
	for _, char := range text {
		if strings.ContainsRune(`.*+?^${}()|[]\`, char) {
			builder.WriteByte('\\')
		}
		builder.WriteRune(char)
	}
	return builder.String()
}

// fnv32 hashes a string's UTF-16 code units with FNV-1a, as an unsigned 32-bit
// integer (DSH `hash`).
func fnv32(text string) uint32 {
	value := uint32(0x811c9dc5)
	for _, unit := range utf16.Encode([]rune(text)) {
		value = (value ^ uint32(unit)) * 0x01000193
	}
	return value
}

// isWordOrDash reports whether one byte is `[\w-]`.
func isWordOrDash(char byte) bool {
	return char == '-' || char == '_' || (char >= '0' && char <= '9') || (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
}

// splitLines splits text on `\r?\n`, the way DSH's `text.split(/\r?\n/)` does.
func splitLines(text string) []string {
	lines := []string{}
	start := 0
	for index := 0; index < len(text); index++ {
		if text[index] == '\n' {
			end := index
			if end > start && text[end-1] == '\r' {
				end--
			}
			lines = append(lines, text[start:end])
			start = index + 1
		}
	}
	return append(lines, text[start:])
}

// contains reports whether values holds one value.
func contains(values []string, value string) bool {
	for _, entry := range values {
		if entry == value {
			return true
		}
	}
	return false
}

// distinct keeps the first appearance order and drops duplicates.
func distinct(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// itoa formats a positive integer.
func itoa(value int) string {
	return fmt.Sprint(value)
}
