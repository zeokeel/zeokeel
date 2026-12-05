// Port of DSH packages/boot/plugin-manager/src/install-spec.ts: reading an
// install spec before any package manager sees it, and the origin of a Git
// spec pinned to one commit.
//
// `dependencySpec` (the spec `pnpm add` accepts for a recorded dependency) is
// not ported: this build never asks pnpm to add anything (HANDOFF §7 D6).

package pluginmanager

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Install spec kinds (DSH `ParsedInstallSpec['kind']`).
const (
	SpecKindRegistry = "registry"
	SpecKindPath     = "path"
	SpecKindTarball  = "tarball"
	SpecKindGit      = "git"
)

// ParsedInstallSpec is one spec read into its form and the parts an
// inspection needs. A git spec and a tarball URL carry the `host` they are
// fetched from, which no registry stands in for; only their dependencies come
// from the registry.
type ParsedInstallSpec struct {
	Kind string
	// Spec is the spec as typed, trimmed.
	Spec string
	// Name and Range are the registry package name and its optional range.
	Name  string
	Range *string
	// Path is the absolute local path of a path or tarball spec.
	Path string
	// Host is the host a git spec or tarball URL is fetched from.
	Host string
}

// InvalidInstallSpecError is a spec neither the package manager nor the
// registry would take; Reason is what the person reads.
type InvalidInstallSpecError struct {
	Spec   string
	Reason string
}

// Error implements error (DSH's message).
func (e *InvalidInstallSpecError) Error() string {
	return "plugin-manager: " + e.Reason + ": " + e.Spec
}

func invalidSpec(spec, reason string) *InvalidInstallSpecError {
	return &InvalidInstallSpecError{Spec: spec, Reason: reason}
}

// The forms pnpm resolves through a git host: a host shorthand, a git URL, or
// a hosted repository URL.
var (
	gitShorthand = regexp.MustCompile(`(?i)^(?:github|gitlab|bitbucket|gist):`)
	gitURL       = regexp.MustCompile(`(?i)^git(?:\+[a-z]+)?://|^git@[^:]+:`)
	hostedRepo   = regexp.MustCompile(`(?i)^https?://[^/]+/[^/]+/[^/#]+(?:\.git)?(?:#.*)?$`)
	// tarballSpec is a tarball, on disk or over HTTP.
	tarballSpec = regexp.MustCompile(`(?i)\.(?:tgz|tar\.gz)(?:#.*)?$`)
	// registryNamePattern is an npm package name: lowercase URL-safe segments,
	// an optional scope, no leading dot or underscore.
	registryNamePattern = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$`)
	// relativePath is a spec that starts with `.` or `..` as a path segment.
	relativePath = regexp.MustCompile(`^\.{1,2}(?:[\\/]|$)`)
	// localPrefix is the `file:`/`link:` prefix pnpm accepts.
	localPrefix = regexp.MustCompile(`^(?:file|link):`)
	// fullCommit is a full SHA-1 commit name, as a fragment parameter.
	fullCommit = regexp.MustCompile(`(?i)^[0-9a-f]{40}$`)
	// scpLike is the `host:path` form (DSH `^([^/:]+):(?!\d)`).
	scpLike = regexp.MustCompile(`^([^/:]+):(.*)$`)
)

// PackageNameMaxLength is the npm package name limit.
const PackageNameMaxLength = 214

// GitShorthandHosts are the hosts pnpm's shorthands stand for.
var GitShorthandHosts = map[string]string{
	"github": "github.com", "gitlab": "gitlab.com", "bitbucket": "bitbucket.org", "gist": "gist.github.com",
}

// gitHost reads the host a git spec is cloned from: the shorthand's host, the
// scp-like user@host, or the URL's host with its port.
func gitHost(spec string) string {
	if match := gitShorthand.FindString(spec); match != "" {
		shorthand := strings.ToLower(strings.TrimSuffix(match, ":"))
		if host, ok := GitShorthandHosts[shorthand]; ok {
			return host
		}
	}
	scp := regexp.MustCompile(`(?i)^git@([^:]+):`).FindStringSubmatch(spec)
	if scp != nil {
		return strings.ToLower(scp[1])
	}
	parsed, err := url.Parse(strings.TrimPrefix(spec, "git+"))
	if err != nil {
		return ""
	}
	return lowerHost(parsed.Host)
}

// lowerHost is the WHATWG URL host form: the host name lower-cased, the port
// kept as written.
func lowerHost(host string) string {
	if index := strings.LastIndex(host, ":"); index != -1 && !strings.Contains(host[index+1:], "]") {
		return strings.ToLower(host[:index]) + host[index:]
	}
	return strings.ToLower(host)
}

// ParseInstallSpec reads a spec into its form. A path must be absolute: the
// Host's working directory means nothing to the person typing into a browser,
// and a relative path resolved against the profile would point inside it.
func ParseInstallSpec(raw string) (ParsedInstallSpec, error) {
	spec := strings.TrimSpace(raw)
	if spec == "" {
		return ParsedInstallSpec{}, invalidSpec(spec, "the package spec must not be empty")
	}
	path := localPrefix.ReplaceAllString(spec, "")
	if path != spec || filepath.IsAbs(path) {
		if !filepath.IsAbs(path) {
			return ParsedInstallSpec{}, invalidSpec(spec, "a local path must be absolute")
		}
		if tarballSpec.MatchString(path) {
			return ParsedInstallSpec{Kind: SpecKindTarball, Spec: spec, Path: path}, nil
		}
		return ParsedInstallSpec{Kind: SpecKindPath, Spec: spec, Path: path}, nil
	}
	if relativePath.MatchString(spec) {
		return ParsedInstallSpec{}, invalidSpec(spec, "a local path must be absolute")
	}
	git := gitShorthand.MatchString(spec) || gitURL.MatchString(spec) || hostedRepo.MatchString(spec)
	if git && !tarballSpec.MatchString(spec) {
		return ParsedInstallSpec{Kind: SpecKindGit, Spec: spec, Host: gitHost(spec)}, nil
	}
	if regexp.MustCompile(`(?i)^https?://`).MatchString(spec) {
		if tarballSpec.MatchString(spec) {
			parsed, err := url.Parse(spec)
			host := ""
			if err == nil {
				host = lowerHost(parsed.Host)
			}
			return ParsedInstallSpec{Kind: SpecKindTarball, Spec: spec, Host: host}, nil
		}
		return ParsedInstallSpec{}, invalidSpec(spec, "a URL must point at a git repository or a tarball")
	}
	at := strings.Index(spec[1:], "@")
	name, rangeValue := spec, ""
	if at != -1 {
		at++
		name, rangeValue = spec[:at], spec[at+1:]
	}
	if len(name) > PackageNameMaxLength || !registryNamePattern.MatchString(name) {
		return ParsedInstallSpec{}, invalidSpec(spec, "not a package name the registry accepts")
	}
	if at != -1 && rangeValue == "" {
		return ParsedInstallSpec{}, invalidSpec(spec, "a version after @ must not be empty")
	}
	parsed := ParsedInstallSpec{Kind: SpecKindRegistry, Spec: spec, Name: name}
	if at != -1 {
		parsed.Range = &rangeValue
	}
	return parsed, nil
}

// ParsedForRegistry is DSH `parsedForRegistry`: a spec read into its form,
// with a spec that cannot be read treated as a registry name.
func ParsedForRegistry(spec string) ParsedInstallSpec {
	parsed, err := ParseInstallSpec(spec)
	if err != nil {
		return ParsedInstallSpec{Kind: SpecKindRegistry, Spec: spec, Name: spec}
	}
	return parsed
}

// PinnedGitOrigin reads the repository directory of a Git spec pinned to a
// full commit: the lower-case host and the repository path without transport,
// user, or `.git`, then `#` and the `path:` directory. Empty for a spec that
// is not Git, or whose fragment is not one full commit and at most one
// `path:` directory.
func PinnedGitOrigin(spec string) string {
	parsed, err := ParseInstallSpec(spec)
	if err != nil {
		return ""
	}
	hash := strings.Index(parsed.Spec, "#")
	if parsed.Kind != SpecKindGit || hash == -1 {
		return ""
	}
	parameters := strings.Split(parsed.Spec[hash+1:], "&")
	var paths, others []string
	for _, part := range parameters {
		if strings.HasPrefix(part, "path:") {
			paths = append(paths, part)
		} else {
			others = append(others, part)
		}
	}
	if len(paths) > 1 || len(others) != 1 || !fullCommit.MatchString(strings.Join(others, "")) {
		return ""
	}
	directory := ""
	if len(paths) == 1 {
		directory = strings.Trim(paths[0][len("path:"):], "/")
	}
	location := parsed.Spec[:hash]
	location = replaceShorthand(location)
	location = regexp.MustCompile(`(?i)^git\+`).ReplaceAllString(location, "")
	location = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*://`).ReplaceAllString(location, "")
	location = regexp.MustCompile(`^[^@/]+@`).ReplaceAllString(location, "")
	// RE2 has no lookahead: an scp-like `host:path` colon becomes `/` unless
	// what follows is a port number.
	if match := scpLike.FindStringSubmatch(location); match != nil && (len(match[2]) == 0 || match[2][0] < '0' || match[2][0] > '9') {
		location = match[1] + "/" + match[2]
	}
	location = strings.TrimRight(location, "/")
	location = regexp.MustCompile(`(?i)\.git$`).ReplaceAllString(location, "")
	if index := strings.Index(location, "/"); index == -1 {
		location = strings.ToLower(location)
	} else {
		location = strings.ToLower(location[:index]) + location[index:]
	}
	return location + "#" + directory
}

// replaceShorthand rewrites a known host shorthand into its host.
func replaceShorthand(location string) string {
	if match := gitShorthand.FindString(location); match != "" {
		shorthand := strings.ToLower(strings.TrimSuffix(match, ":"))
		if host, ok := GitShorthandHosts[shorthand]; ok {
			return host + "/" + location[len(match):]
		}
	}
	return location
}

// Executable existence check for Inspect's local-path forms.
var statPath = func(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
