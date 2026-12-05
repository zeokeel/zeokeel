// Port of DSH packages/experimental/client-ui-forge/src/layers.ts: review
// layers of changed files, decided by a repository's root `.gitattributes`, the
// panel's configured globs, and the built-in rules.
//
// DSH matches the configured globs with picomatch; globMatch below implements
// the picomatch subset those globs use (`*`, `**`, `?`, `[...]`, `{a,b}`), with
// `dot: true` as DSH configures it (see PARITY.md).

package clientuiforge

import (
	"strings"
)

// ATTRIBUTES_PATH is the path of the attributes file read beside each diff.
const ATTRIBUTES_PATH = ".gitattributes"

// LAYER_ATTRIBUTE is the attribute that names a file's layer.
const LAYER_ATTRIBUTE = "dsh-review-layer"

// GENERATED is the attribute GitHub Linguist reads to treat a file as generated.
const GENERATED = "linguist-generated"

// BUILT_IN_TEST_PATHS are tests, test data, snapshots, locale dictionaries, and
// lockfiles by the default conventions of their tools.
var BUILT_IN_TEST_PATHS = []string{
	"**/test/**", "**/tests/**", "**/Tests/**", "**/__tests__/**", "**/spec/**", "**/e2e/**", "**/testdata/**", "**/__mocks__/**",
	"**/__fixtures__/**", "**/*.Tests/**",
	"**/*.spec.*", "**/*.test.*", "**/*.e2e.*", "**/*_test.go", "**/test_*.py", "**/*_test.py", "**/conftest.py", "**/*_spec.rb",
	"**/__snapshots__/**", "**/*.snap",
	"**/locales/**", "**/*.po", "**/*.pot", "**/*.lproj/*.strings", "**/res/values-*/strings.xml",
	"**/package-lock.json", "**/npm-shrinkwrap.json", "**/pnpm-lock.yaml", "**/yarn.lock", "**/bun.lock", "**/bun.lockb", "**/Cargo.lock",
	"**/go.sum", "**/poetry.lock", "**/uv.lock", "**/Pipfile.lock", "**/Gemfile.lock", "**/composer.lock", "**/Package.resolved",
	"**/packages.lock.json", "**/gradle.lockfile", "**/pubspec.lock", "**/mix.lock", "**/flake.lock",
}

// BUILT_IN_INTERFACE_PATHS are package manifests, type declarations, stubs,
// headers, and interface definitions.
var BUILT_IN_INTERFACE_PATHS = []string{
	"**/package.json", "**/go.mod", "**/Cargo.toml", "**/pyproject.toml", "**/setup.py", "**/setup.cfg", "**/Gemfile", "**/*.gemspec",
	"**/pom.xml", "**/build.gradle", "**/build.gradle.kts", "**/*.csproj", "**/Package.swift", "**/composer.json", "**/pubspec.yaml",
	"**/mix.exs",
	"**/*.d.ts", "**/*.d.mts", "**/*.d.cts", "**/*.pyi", "**/*.h", "**/*.hpp",
	"**/*.proto", "**/*.graphql", "**/*.graphqls", "**/*.thrift", "**/openapi.{json,yaml,yml}", "**/swagger.{json,yaml,yml}",
}

// PathAttributes is what a repository's attributes say about one path.
type PathAttributes struct {
	// Layer is the layer `dsh-review-layer` names, nil while unspecified.
	Layer *ForgeFileLayer
	// Generated says whether `linguist-generated` is set.
	Generated bool
}

// globMatch compiles globs into one matcher: `*` matches dot files and never
// crosses `/`; an empty list matches nothing.
func globMatch(globs []string) func(path string) bool {
	if len(globs) == 0 {
		return func(string) bool { return false }
	}
	matchers := []tokenMatcher{}
	for _, glob := range globs {
		for _, expanded := range expandBraces(glob) {
			if tokens, ok := compileGlob(expanded); ok {
				matchers = append(matchers, tokenMatcher{tokens: tokens})
			}
		}
	}
	return func(path string) bool {
		for _, matcher := range matchers {
			if matcher.Match(path) {
				return true
			}
		}
		return false
	}
}

// expandBraces expands `{a,b}` alternatives, as picomatch's brace expansion does.
func expandBraces(pattern string) []string {
	open := -1
	for index := 0; index < len(pattern); index++ {
		if pattern[index] == '\\' {
			index++
			continue
		}
		if pattern[index] == '{' {
			open = index
			break
		}
	}
	if open < 0 {
		return []string{pattern}
	}
	depth := 0
	end := -1
	parts := []string{}
	partStart := open + 1
	for index := open; index < len(pattern); index++ {
		switch pattern[index] {
		case '\\':
			index++
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = index
				parts = append(parts, pattern[partStart:index])
			}
		case ',':
			if depth == 1 {
				parts = append(parts, pattern[partStart:index])
				partStart = index + 1
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return []string{pattern}
	}
	head, tail := pattern[:open], pattern[end+1:]
	expanded := []string{}
	for _, part := range parts {
		for _, rest := range expandBraces(head + part + tail) {
			expanded = append(expanded, rest)
		}
	}
	return expanded
}

// compileGlob turns one glob into pattern elements with picomatch's meaning.
func compileGlob(pattern string) ([]wildToken, bool) {
	runes := []rune(pattern)
	tokens := []wildToken{}
	for index := 0; index < len(runes); index++ {
		char := runes[index]
		switch char {
		case '\\':
			if index+1 >= len(runes) {
				tokens = append(tokens, wildToken{kind: 'l', char: '\\'})
				continue
			}
			tokens = append(tokens, wildToken{kind: 'l', char: runes[index+1]})
			index++
		case '?':
			tokens = append(tokens, wildToken{kind: '?'})
		case '*':
			last := index
			for last+1 < len(runes) && runes[last+1] == '*' {
				last++
			}
			var after rune
			hasAfter := last+1 < len(runes)
			if hasAfter {
				after = runes[last+1]
			}
			crossing := last > index && (index == 0 || runes[index-1] == '/') && (!hasAfter || after == '/')
			switch {
			case crossing && hasAfter && after == '/':
				tokens = append(tokens, wildToken{kind: '/'})
				index = last + 1
			case crossing:
				tokens = append(tokens, wildToken{kind: 'S'})
				index = last
			default:
				tokens = append(tokens, wildToken{kind: '*'})
				index = last
			}
		case '[':
			result := globBracket(runes, index)
			if !result.ok {
				return nil, false
			}
			tokens = append(tokens, result.token)
			index = result.end
		default:
			tokens = append(tokens, wildToken{kind: 'l', char: char})
		}
	}
	return tokens, true
}

// globBracket translates the bracket expression starting at pattern[start].
func globBracket(pattern []rune, start int) wildBracketResult {
	index := start + 1
	negated := index < len(pattern) && (pattern[index] == '!' || pattern[index] == '^')
	if negated {
		index++
	}
	items := []wildClassItem{}
	for first := true; first || (index < len(pattern) && pattern[index] != ']'); first = false {
		if index >= len(pattern) {
			return wildBracketResult{}
		}
		char := pattern[index]
		if char == '\\' {
			index++
			if index >= len(pattern) {
				return wildBracketResult{}
			}
			char = pattern[index]
		}
		if index+1 < len(pattern) && pattern[index+1] == '-' && index+2 < len(pattern) && pattern[index+2] != ']' {
			end := pattern[index+2]
			index += 2
			if char <= end {
				items = append(items, wildClassItem{lo: char, hi: end})
			} else {
				items = append(items, wildClassItem{lo: char, hi: char})
			}
			index++
			continue
		}
		items = append(items, wildClassItem{lo: char, hi: char})
		index++
	}
	return wildBracketResult{token: wildToken{kind: '[', neg: negated, items: items}, end: index, ok: true}
}

// AttributesOf reads the review attributes a `.gitattributes` text gives each path.
func AttributesOf(attributes string) func(path string) PathAttributes {
	type rule struct {
		match    func(string) bool
		layer    *ForgeFileLayer
		layerSet bool
		// generated is nil while the attribute is unspecified.
		generated *bool
		genSet    bool
	}
	rules := []rule{}
	for _, raw := range splitLines(attributes) {
		fields := strings.Fields(strings.TrimSpace(raw))
		if len(fields) == 0 {
			continue
		}
		pattern := fields[0]
		if pattern == "" || strings.HasPrefix(pattern, "#") || strings.HasPrefix(pattern, "[attr]") ||
			strings.HasPrefix(pattern, `"`) || strings.HasPrefix(pattern, "!") || strings.HasSuffix(pattern, "/") {
			continue
		}
		var layer *ForgeFileLayer
		layerSet := false
		var generated *bool
		genSet := false
		for _, field := range fields[1:] {
			yes, no := true, false
			switch {
			case field == GENERATED || field == GENERATED+"=true":
				generated, genSet = &yes, true
			case field == "-"+GENERATED || field == GENERATED+"=false":
				generated, genSet = &no, true
			case field == "!"+GENERATED:
				generated, genSet = nil, true
			case strings.HasPrefix(field, LAYER_ATTRIBUTE+"="):
				value := field[len(LAYER_ATTRIBUTE)+1:]
				layerSet = true
				if value == LayerInterface || value == LayerImplementation || value == LayerTest {
					assigned := value
					layer = &assigned
				} else {
					layer = nil
				}
			case field == "-"+LAYER_ATTRIBUTE || field == "!"+LAYER_ATTRIBUTE:
				layer, layerSet = nil, true
			}
		}
		test, ok := Wildmatch(strings.TrimPrefix(pattern, "/"))
		if !ok || (!layerSet && !genSet) {
			continue
		}
		match := test
		if !strings.Contains(pattern, "/") {
			match = func(path string) bool { return test(path[strings.LastIndex(path, "/")+1:]) }
		}
		rules = append(rules, rule{match: match, layer: layer, layerSet: layerSet, generated: generated, genSet: genSet})
	}
	return func(path string) PathAttributes {
		var layer *ForgeFileLayer
		var generated *bool
		for _, held := range rules {
			if !held.match(path) {
				continue
			}
			if held.layerSet {
				layer = held.layer
			}
			if held.genSet {
				generated = held.generated
			}
		}
		result := PathAttributes{Layer: layer}
		if generated != nil {
			result.Generated = *generated
		}
		return result
	}
}

// FileLayers classifies changed files into review layers.
type FileLayers struct {
	rules []struct {
		layer ForgeFileLayer
		match func(string) bool
	}
}

// NewFileLayers builds the rules: configured test globs, configured interface
// globs, the built-in test globs, then the built-in interface globs.
func NewFileLayers(testPaths, interfacePaths []string) *FileLayers {
	layers := &FileLayers{}
	layers.rules = []struct {
		layer ForgeFileLayer
		match func(string) bool
	}{
		{LayerTest, globMatch(testPaths)},
		{LayerInterface, globMatch(interfacePaths)},
		{LayerTest, globMatch(BUILT_IN_TEST_PATHS)},
		{LayerInterface, globMatch(BUILT_IN_INTERFACE_PATHS)},
	}
	return layers
}

// Classify places each file in its layer.
func (l *FileLayers) Classify(files []ParsedDiffFile, attributes string) []ForgeDiffFile {
	attributesAt := AttributesOf(attributes)
	classified := make([]ForgeDiffFile, 0, len(files))
	for _, file := range files {
		found := attributesAt(file.Path)
		ruled := LayerImplementation
		switch {
		case found.Layer != nil:
			ruled = *found.Layer
		case found.Generated:
			ruled = LayerTest
		default:
			for _, rule := range l.rules {
				if rule.match(file.Path) {
					ruled = rule.layer
					break
				}
			}
		}
		file.Layer = ruled
		classified = append(classified, file)
	}
	return classified
}
