// Port of DSH packages/util/plugin-market-index/src/index.ts.
//
// Plugin market index format 1: JSON validation, relative icon resolution,
// and install arguments. The format is defined by the plugin market index
// format Agent Note; readers and generators share this validator.

package pluginmarketindex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	pm "github.com/zeokeel/zeokeel/packages/util/package-manifest"
)

// MarketIndexError is an index that violates format 1; Path is the JSON path
// of the offending value, such as `$.plugins[0].versions[1].version`.
type MarketIndexError struct {
	Path   string
	Reason string
}

func (e *MarketIndexError) Error() string { return e.Path + " " + e.Reason }

var (
	languageID     = regexp.MustCompile(`^[a-z]{2,8}(?:-[a-z0-9]{1,8})*$`)
	packageNameRe  = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$`)
	numericSrc     = `(?:0|[1-9][0-9]*)`
	prereleasePart = `(?:` + numericSrc + `|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)`
	// semverRe is the SemVer 2.0.0 grammar for one exact version.
	semverRe = regexp.MustCompile(`^` + numericSrc + `\.` + numericSrc + `\.` + numericSrc + `(?:-` + prereleasePart +
		`(?:\.` + prereleasePart + `)*)?(?:\+[0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*)?$`)
	commitRe      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	pathSegmentRe = regexp.MustCompile(`^[A-Za-z0-9._@+-]+$`)
	dataIconRe    = regexp.MustCompile(`^data:(?:image/svg\+xml|image/png|image/jpeg|image/webp);base64,([A-Za-z0-9+/]*={0,2})$`)
	base64Re      = regexp.MustCompile(`^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$`)
	repoPathRe    = regexp.MustCompile(`^(?:/[^/]+){2,}$`)
	tarballRe     = regexp.MustCompile(`(?i)\.(?:tgz|tar\.gz)$`)
)

const packageNameMaxLength = 214

// MaxInlineIconBytes is the largest decoded payload of an inline `data:`
// icon, in bytes (DSH MAX_INLINE_ICON_BYTES).
const MaxInlineIconBytes = 32 * 1024

const maxPublishTimestamp = 1e11

// failure is a panic payload unwound to ParseMarketIndex, mirroring DSH's
// `fail(): never`.
type failure struct{ err error }

func fail(path, reason string) {
	panic(failure{&MarketIndexError{Path: path, Reason: reason}})
}

// jsonString is JSON.stringify for one string.
func jsonString(value string) string {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimSuffix(buf.String(), "\n")
}

type jsonObj struct {
	keys   []string
	values map[string]any
}

func (o jsonObj) has(key string) bool {
	_, ok := o.values[key]
	return ok
}

func (o jsonObj) get(key string) any { return o.values[key] }

func objectAt(value any, path string) jsonObj {
	keys, values, ok := entriesOf(value)
	if !ok {
		fail(path, "must be an object")
	}
	return jsonObj{keys: keys, values: values}
}

func stringAt(value any, path string) string {
	text, ok := value.(string)
	if !ok || jsTrim(text) == "" {
		fail(path, "must be a string with a non-whitespace character")
	}
	return text
}

func localizedText(value any, path string) pm.LocalizedText {
	if text, ok := value.(string); ok {
		return pm.PlainText(stringAt(text, path))
	}
	object := objectAt(value, path)
	text := pm.LocalizedText{Locales: []pm.LocaleText{}}
	hasEn := false
	for _, language := range object.keys {
		if !languageID.MatchString(language) {
			fail(path+"."+language, "must be keyed by a lowercase language id")
		}
		text.Locales = append(text.Locales, pm.LocaleText{Language: language, Text: stringAt(object.get(language), path+"."+language)})
		hasEn = hasEn || language == "en"
	}
	if !hasEn {
		fail(path, "must contain en")
	}
	return text
}

func declarations[T any](value any, path string, read func(object jsonObj, path string) T) Record[T] {
	var result Record[T]
	object := objectAt(value, path)
	for _, id := range object.keys {
		if id == "" {
			fail(path, "must not declare an empty id")
		}
		result.set(id, read(objectAt(object.get(id), path+"."+id), path+"."+id))
	}
	return result
}

func declaration(object jsonObj, path string) MarketDeclaration {
	return MarketDeclaration{Title: localizedText(object.get("title"), path+".title")}
}

func sortKeyDeclaration(object jsonObj, path string) MarketSortKeyDeclaration {
	order, _ := object.get("order").(string)
	if order != "asc" && order != "desc" {
		fail(path+".order", `must be "asc" or "desc"`)
	}
	return MarketSortKeyDeclaration{Title: localizedText(object.get("title"), path+".title"), Order: order}
}

func indexMetadata(value any, present bool, path string) MarketIndexMetadata {
	object := jsonObj{}
	if present {
		object = objectAt(value, path)
	}
	var metadata MarketIndexMetadata
	if object.has("categories") {
		metadata.Categories = declarations(object.get("categories"), path+".categories", declaration)
	}
	if object.has("labels") {
		metadata.Labels = declarations(object.get("labels"), path+".labels", declaration)
	}
	if object.has("sortKeys") {
		metadata.SortKeys = declarations(object.get("sortKeys"), path+".sortKeys", sortKeyDeclaration)
	}
	return metadata
}

func declaredID(value any, path string, declared func(string) bool) string {
	id := stringAt(value, path)
	if !declared(id) {
		fail(path, "references undeclared id "+jsonString(id))
	}
	return id
}

func pluginMetadata(value any, present bool, path string, index MarketIndexMetadata) MarketPluginMetadata {
	object := jsonObj{}
	if present && value != nil {
		object = objectAt(value, path)
	}
	field := func(key string) (any, bool) {
		if !object.has(key) || object.get(key) == nil {
			return nil, false
		}
		return object.get(key), true
	}
	metadata := MarketPluginMetadata{Keywords: []string{}, Labels: []string{}}
	if member, ok := field("category"); ok {
		metadata.Category = declaredID(member, path+".category", index.Categories.Has)
	}
	if member, ok := field("keywords"); ok {
		at := path + ".keywords"
		list, isList := member.([]any)
		if !isList {
			fail(at, "must be an array")
		}
		for position, keyword := range list {
			text, isString := keyword.(string)
			if !isString {
				fail(at+"["+strconv.Itoa(position)+"]", "must be a string")
			}
			metadata.Keywords = append(metadata.Keywords, text)
		}
	}
	if member, ok := field("labels"); ok {
		at := path + ".labels"
		list, isList := member.([]any)
		if !isList {
			fail(at, "must be an array")
		}
		for position, label := range list {
			metadata.Labels = append(metadata.Labels, declaredID(label, at+"["+strconv.Itoa(position)+"]", index.Labels.Has))
		}
		for i, id := range metadata.Labels {
			if slices.Contains(metadata.Labels[:i], id) {
				fail(at, "must not repeat a label")
			}
		}
	}
	if member, ok := field("sortKeys"); ok {
		at := path + ".sortKeys"
		values := objectAt(member, at)
		for _, id := range values.keys {
			declaredID(id, at+"."+id, index.SortKeys.Has)
			sortValue := values.get(id)
			if sortValue == nil {
				continue
			}
			number, isNumber := sortValue.(float64)
			if !isNumber || math.IsNaN(number) || math.IsInf(number, 0) {
				fail(at+"."+id, "must be a finite number")
			}
			metadata.SortKeys.set(id, number)
		}
	}
	return metadata
}

func httpURL(value any, path string, protocols []string) *whatwgURL {
	text := stringAt(value, path)
	url, ok := newURL(text, "")
	if !ok {
		// Unparseable text: report the rule instead of the parser message.
		fail(path, "must be an absolute URL")
	}
	if !slices.Contains(protocols, url.protocol()) {
		fail(path, "must use "+strings.Join(protocols, " or "))
	}
	if url.username != "" || url.password != "" {
		fail(path, "must not contain credentials")
	}
	if href := url.href(); strings.Contains(href, "?") || strings.Contains(href, "#") {
		fail(path, "must not contain a query or fragment")
	}
	return url
}

// homepageURL is an absolute http(s) URL; npm `homepage` values often carry a
// `#readme` fragment, so fragments and queries are kept.
func homepageURL(value any, path string) string {
	text := stringAt(value, path)
	url, ok := newURL(text, "")
	if !ok {
		fail(path, "must be an absolute URL")
	}
	if url.scheme != "https" && url.scheme != "http" {
		fail(path, "must use https: or http:")
	}
	return url.href()
}

func gitURL(value any, path string) string {
	url := httpURL(value, path, []string{"https:"})
	if url.href() != value {
		fail(path, "must be a canonical URL")
	}
	if !repoPathRe.MatchString(url.pathname()) {
		fail(path, "must name a repository with at least two path segments")
	}
	if tarballRe.MatchString(url.pathname()) {
		fail(path, "must name a repository, not a tarball")
	}
	return url.href()
}

func packagePath(value any, path string) string {
	text := stringAt(value, path)
	for _, segment := range strings.Split(text, "/") {
		if segment == "." || segment == ".." || !pathSegmentRe.MatchString(segment) {
			fail(path, "must be a relative directory of letters, digits, and ._@+- segments without . or ..")
		}
	}
	return text
}

func repository(value any, path string) *MarketRepository {
	object := objectAt(value, path)
	repo := &MarketRepository{URL: httpURL(object.get("url"), path+".url", []string{"https:", "http:"}).href()}
	if object.has("directory") {
		repo.Directory = packagePath(object.get("directory"), path+".directory")
	}
	return repo
}

func source(value any, path string) MarketSource {
	object := objectAt(value, path)
	switch object.get("type") {
	case "npm":
		out := MarketSource{Type: "npm"}
		if object.has("registry") {
			out.Registry = httpURL(object.get("registry"), path+".registry", []string{"https:", "http:"}).href()
		}
		return out
	case "git":
		commit := stringAt(object.get("commit"), path+".commit")
		if !commitRe.MatchString(commit) {
			fail(path+".commit", "must be a lowercase 40-hex-digit commit SHA")
		}
		dir := ""
		if object.has("path") {
			dir = packagePath(object.get("path"), path+".path")
		}
		return MarketSource{Type: "git", URL: gitURL(object.get("url"), path+".url"), Commit: commit, Path: dir}
	}
	fail(path+".type", `must be "npm" or "git"`)
	return MarketSource{}
}

func engines(value any, path string) MarketEngines {
	object := objectAt(value, path)
	if !object.has("dsh") {
		return MarketEngines{}
	}
	at := path + ".dsh"
	dshRange := stringAt(object.get("dsh"), at)
	if strings.HasPrefix(dshRange, "workspace:") {
		fail(at, "must not be a workspace: range")
	}
	if _, ok := semverValidRange(dshRange); !ok {
		fail(at, "must be a SemVer range")
	}
	return MarketEngines{Dsh: dshRange}
}

func icon(value any, path string, indexURL *whatwgURL) string {
	text := stringAt(value, path)
	if strings.HasPrefix(text, "data:") {
		m := dataIconRe.FindStringSubmatch(text)
		if m == nil || m[1] == "" || !base64Re.MatchString(m[1]) {
			fail(path, "must be a base64 SVG, PNG, JPEG, or WebP data URL")
		}
		payload := m[1]
		bytes := len(payload) / 4 * 3
		if strings.HasSuffix(payload, "==") {
			bytes -= 2
		} else if strings.HasSuffix(payload, "=") {
			bytes--
		}
		if bytes > MaxInlineIconBytes {
			fail(path, fmt.Sprintf("must not exceed %d KiB of decoded bytes", MaxInlineIconBytes/1024))
		}
		return text
	}
	if strings.HasPrefix(indexURL.protocol(), "git+") && !canParseURL(text, "") {
		fail(path, "Git indexes require an absolute HTTPS or inline icon URL")
	}
	resolved, ok := newURL(text, indexURL.href())
	if !ok {
		// Unresolvable reference: report the rule instead of the parser message.
		fail(path, "must be a URL reference")
	}
	if resolved.scheme != "https" && (resolved.origin() == "null" || resolved.origin() != indexURL.origin()) {
		fail(path, "must resolve to https or the index origin")
	}
	return resolved.href()
}

func marketVersion(value any, path string) MarketVersion {
	object := objectAt(value, path)
	version := stringAt(object.get("version"), path+".version")
	if !semverRe.MatchString(version) {
		fail(path+".version", "must be an exact SemVer version")
	}
	timestamp, isNumber := object.get("publishTimestamp").(float64)
	if !isNumber || timestamp != math.Trunc(timestamp) || math.IsInf(timestamp, 0) || timestamp < 0 || timestamp >= maxPublishTimestamp {
		fail(path+".publishTimestamp", "must be an integer number of Unix seconds in [0, 10^11)")
	}
	out := MarketVersion{Version: version, PublishTimestamp: int64(timestamp), Source: source(object.get("source"), path+".source")}
	if object.has("engines") {
		out.Engines = engines(object.get("engines"), path+".engines")
	}
	return out
}

func versions(value any, path string) []MarketVersion {
	list, ok := value.([]any)
	if !ok || len(list) == 0 {
		fail(path, "must be a non-empty array")
	}
	seen := map[string]bool{}
	parsed := make([]MarketVersion, 0, len(list))
	for position, member := range list {
		at := path + "[" + strconv.Itoa(position) + "]"
		entry := marketVersion(member, at)
		if seen[entry.Version] {
			fail(at+".version", "duplicates "+entry.Version)
		}
		seen[entry.Version] = true
		parsed = append(parsed, entry)
	}
	var sortErr error
	slices.SortStableFunc(parsed, func(left, right MarketVersion) int {
		order, err := semverRcompare(left.Version, right.Version)
		if err != nil && sortErr == nil {
			sortErr = err
		}
		return order
	})
	if sortErr != nil {
		// semver throws a TypeError (not a MarketIndexError) for a version it
		// cannot represent, such as a component above 2^53-1.
		panic(failure{sortErr})
	}
	return parsed
}

func plugin(value any, path string, index MarketIndexMetadata, indexURL *whatwgURL) MarketPlugin {
	object := objectAt(value, path)
	name := stringAt(object.get("name"), path+".name")
	if len(utf16.Encode([]rune(name))) > packageNameMaxLength || !packageNameRe.MatchString(name) {
		fail(path+".name", "must be a valid npm package name")
	}
	out := MarketPlugin{Name: name}
	if object.has("title") {
		title := localizedText(object.get("title"), path+".title")
		out.Title = &title
	}
	if object.has("description") {
		description := localizedText(object.get("description"), path+".description")
		out.Description = &description
	}
	if object.has("icon") {
		out.Icon = icon(object.get("icon"), path+".icon", indexURL)
	}
	if object.has("author") {
		out.Author = stringAt(object.get("author"), path+".author")
	}
	if object.has("homepage") {
		out.Homepage = homepageURL(object.get("homepage"), path+".homepage")
	}
	if object.has("repository") {
		out.Repository = repository(object.get("repository"), path+".repository")
	}
	out.Metadata = pluginMetadata(object.get("metadata"), object.has("metadata"), path+".metadata", index)
	out.Versions = versions(object.get("versions"), path+".versions")
	return out
}

// ParseMarketIndex validates a parsed format-1 index (from DecodeJSON, or
// encoding/json's map[string]any form). Members the format does not define
// are ignored and dropped. Null plugin metadata fields normalize like absent
// fields; null sort values are omitted, while zero is retained. indexURL is
// the absolute URL the index was read from; relative icon references resolve
// against it. It returns the validated index with absent metadata groups and
// lists filled with empty values, and each plugin's versions in descending
// SemVer precedence, or a *MarketIndexError for the first violated rule.
func ParseMarketIndex(value any, indexURL string) (index *MarketIndex, err error) {
	defer func() {
		if r := recover(); r != nil {
			f, ok := r.(failure)
			if !ok {
				panic(r)
			}
			index, err = nil, f.err
		}
	}()
	base, ok := newURL(indexURL, "")
	if !ok {
		fail("$", "index URL "+jsonString(indexURL)+" must be an absolute URL")
	}
	object := objectAt(value, "$")
	if format, _ := object.get("format").(float64); format != 1 {
		fail("$.format", "must be 1")
	}
	metadata := indexMetadata(object.get("metadata"), object.has("metadata"), "$.metadata")
	list, isList := object.get("plugins").([]any)
	if !isList {
		fail("$.plugins", "must be an array")
	}
	names := map[string]bool{}
	plugins := make([]MarketPlugin, 0, len(list))
	for position, entry := range list {
		parsed := plugin(entry, "$.plugins["+strconv.Itoa(position)+"]", metadata, base)
		if names[parsed.Name] {
			fail("$.plugins["+strconv.Itoa(position)+"].name", "duplicates "+parsed.Name)
		}
		names[parsed.Name] = true
		plugins = append(plugins, parsed)
	}
	out := &MarketIndex{Format: 1, Title: localizedText(object.get("title"), "$.title"), Metadata: metadata, Plugins: plugins}
	if object.has("description") {
		description := localizedText(object.get("description"), "$.description")
		out.Description = &description
	}
	return out, nil
}

// ParseMarketIndexJSON is ParseMarketIndex(JSON.parse(data), indexURL).
func ParseMarketIndexJSON(data []byte, indexURL string) (*MarketIndex, error) {
	value, err := DecodeJSON(data)
	if err != nil {
		return nil, err
	}
	return ParseMarketIndex(value, indexURL)
}

// MarketInstallTargetOf (DSH marketInstallTarget) builds the arguments that install one exact version:
// `name@version` for npm, and a `git+https` URL pinned to the commit, with
// pnpm's `path:` parameter for a package directory, for Git. It returns the
// install spec and the registry to ask first, when the version names one.
func MarketInstallTargetOf(name string, version MarketVersion) MarketInstallTarget {
	from := version.Source
	if from.Type == "npm" {
		return MarketInstallTarget{Spec: name + "@" + version.Version, Registry: from.Registry}
	}
	repo := from.URL
	if !strings.HasSuffix(repo, ".git") {
		repo += ".git"
	}
	spec := "git+" + repo + "#" + from.Commit
	if from.Path != "" {
		spec += "&path:/" + from.Path
	}
	return MarketInstallTarget{Spec: spec}
}
