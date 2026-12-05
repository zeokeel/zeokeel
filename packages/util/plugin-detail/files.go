// Port of DSH packages/util/plugin-detail/src/files.ts.
//
// Read-only file sources for plugin detail documents: a local package
// directory and published npm package versions on public file CDNs, with
// bounded HTTP reads. Sources keep no state between calls.

package plugindetail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// DetailFailure is a read that must not fall back: the source exists but
// refused, failed, or exceeded a limit.
type DetailFailure struct {
	// Reason is the failure kind a reader reports.
	Reason DetailFailureReason
	// Message is the diagnostic, naming the source.
	Message string
	// Cause is the underlying error, if any.
	Cause error
}

// NewDetailFailure builds a DetailFailure.
func NewDetailFailure(reason DetailFailureReason, message string, cause error) *DetailFailure {
	return &DetailFailure{Reason: reason, Message: message, Cause: cause}
}

func (e *DetailFailure) Error() string { return e.Message }

// Unwrap returns the underlying error.
func (e *DetailFailure) Unwrap() error { return e.Cause }

// AsDetailFailure returns the DetailFailure in err's chain.
func AsDetailFailure(err error) (*DetailFailure, bool) {
	var failure *DetailFailure
	ok := errors.As(err, &failure)
	return failure, ok
}

// FoundFile is one file found by name lookup.
type FoundFile struct {
	// Path is `/`-separated and relative to the source root.
	Path  string
	Bytes []byte
}

// DetailFiles is files below one root, read by `/`-separated relative paths
// that never start with `/` or contain `.` or `..` segments.
type DetailFiles interface {
	// Key is the identity of the files' content: two sources with the same key
	// read the same bytes.
	Key() string
	// Read reads one regular file: its bytes, or ok=false when it does not
	// exist. It fails with a *DetailFailure when the source fails or the file
	// exceeds maxBytes; ctx cancels the read.
	Read(ctx context.Context, path string, maxBytes int64) (bytes []byte, ok bool, err error)
	// Readme reads the README of a directory (`''` for the root):
	// `README.md`, `README.markdown`, or `README` in any letter case; nil when
	// the directory has none.
	Readme(ctx context.Context, dir string, maxBytes int64) (*FoundFile, error)
}

// ReadmeNames are the README names tried in order where a source cannot list
// a directory (DSH README_NAMES).
var ReadmeNames = []string{"README.md", "readme.md", "Readme.md", "README.markdown", "README"}

var readmePattern = regexp.MustCompile(`(?i)^readme(?:\.md|\.markdown)?$`)

// JoinPath joins a directory (`”` for the root) and a path relative to it
// into a root-relative path.
func JoinPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

// ReadmeName picks the README entry of a directory listing by the order of
// ReadmeNames, then by name; "" when there is none.
func ReadmeName(names []string) string {
	rank := func(name string) int {
		if index := slices.Index(ReadmeNames, name); index != -1 {
			return index
		}
		return len(ReadmeNames)
	}
	var candidates []string
	for _, name := range names {
		if readmePattern.MatchString(name) {
			candidates = append(candidates, name)
		}
	}
	slices.SortStableFunc(candidates, func(a, b string) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		if a < b {
			return -1
		}
		return 1
	})
	if len(candidates) == 0 {
		return ""
	}
	return candidates[0]
}

// ReadFile reads one file: its bytes, or ok=false when it is absent.
type ReadFile func(ctx context.Context, path string, maxBytes int64) ([]byte, bool, error)

// ReadmeByName reads the first README of names (ReadmeNames when nil) that
// exists, for sources that cannot list a directory; nil when none exists.
func ReadmeByName(ctx context.Context, read ReadFile, dir string, maxBytes int64, names []string) (*FoundFile, error) {
	if names == nil {
		names = ReadmeNames
	}
	for _, name := range names {
		path := JoinPath(dir, name)
		bytes, ok, err := read(ctx, path, maxBytes)
		if err != nil {
			return nil, err
		}
		if ok {
			return &FoundFile{Path: path, Bytes: bytes}, nil
		}
	}
	return nil, nil
}

func tooLarge(label string, maxBytes int64) *DetailFailure {
	return NewDetailFailure(ReasonTooLarge, fmt.Sprintf("%s exceeds %d bytes", label, maxBytes), nil)
}

type localSource struct {
	root     string
	revision string
}

// LocalFiles is the files of a local package directory (absolute root). A
// path whose real location leaves the directory reads as absent. revision is
// the installed version, so a reinstalled package reads as different files.
func LocalFiles(root, revision string) DetailFiles {
	return &localSource{root: root, revision: revision}
}

func (s *localSource) Key() string { return "local:" + s.root + "@" + s.revision }

func (s *localSource) Read(_ context.Context, path string, maxBytes int64) ([]byte, bool, error) {
	base, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		// A missing file or directory, or one the process may not read, is a
		// file the package does not provide.
		return nil, false, nil
	}
	file, err := filepath.EvalSymlinks(filepath.Join(append([]string{base}, strings.Split(path, "/")...)...))
	if err != nil {
		return nil, false, nil
	}
	inside, err := filepath.Rel(base, file)
	if err != nil || inside == "." || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return nil, false, nil
	}
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return nil, false, nil
	}
	if info.Size() > maxBytes {
		return nil, false, tooLarge(path, maxBytes)
	}
	bytes, err := os.ReadFile(file)
	if err != nil {
		return nil, false, err
	}
	// The file grew between its size check and its read.
	if int64(len(bytes)) > maxBytes {
		return nil, false, tooLarge(path, maxBytes)
	}
	return bytes, true, nil
}

// EmbeddedFiles is the file source of a package this build ships instead of
// installing: a tree of an `embed.FS` (ZeoKeel's frontend artifacts) and the
// package's directory in it. A caller hands one in when the package has no
// directory on this machine, so the detail document, its images and its README
// read from the embedded copy exactly as a `LocalFiles` source reads from disk
// (request windows, byte limits and the reason taxonomy are shared).
//
// Paths are `/`-separated and relative to the package root, like every other
// source: the package name is not part of them.
type EmbeddedFiles struct {
	// FS is the embedded tree the package lives in.
	FS fs.FS
	// Prefix is the package's directory inside FS, `/`-separated.
	Prefix string
	// Revision is the package version the source identifies.
	Revision string
}

func (s *EmbeddedFiles) Key() string { return "embedded:" + s.Prefix + "@" + s.Revision }

func (s *EmbeddedFiles) Read(ctx context.Context, path string, maxBytes int64) ([]byte, bool, error) {
	if s.FS == nil || !safeRelative(path) || !safeRelative(s.Prefix) {
		return nil, false, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	content, err := fs.ReadFile(s.FS, s.Prefix+"/"+path)
	if err != nil {
		// A missing file is a file the package does not provide.
		return nil, false, nil
	}
	if int64(len(content)) > maxBytes {
		return nil, false, tooLarge(path, maxBytes)
	}
	return content, true, nil
}

func (s *EmbeddedFiles) Readme(ctx context.Context, dir string, maxBytes int64) (*FoundFile, error) {
	if s.FS == nil || !safeRelative(dir) || !safeRelative(s.Prefix) {
		return nil, nil
	}
	entries, err := fs.ReadDir(s.FS, path.Join(s.Prefix, dir))
	if err != nil {
		// An absent directory has no README.
		return nil, nil
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() || entry.Type()&fs.ModeSymlink != 0 {
			names = append(names, entry.Name())
		}
	}
	name := ReadmeName(names)
	if name == "" {
		return nil, nil
	}
	target := JoinPath(dir, name)
	bytes, ok, err := s.Read(ctx, target, maxBytes)
	if err != nil || !ok {
		return nil, err
	}
	return &FoundFile{Path: target, Bytes: bytes}, nil
}

// safeRelative accepts a `/`-separated path that stays inside its root: no
// leading `/`, no `.` or `..` segment, no backslash and no NUL.
func safeRelative(value string) bool {
	if value == "" {
		return true
	}
	if strings.HasPrefix(value, "/") || strings.ContainsRune(value, '\\') || strings.ContainsRune(value, 0) {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func (s *localSource) Readme(ctx context.Context, dir string, maxBytes int64) (*FoundFile, error) {
	parts := []string{s.root}
	if dir != "" {
		parts = append(parts, strings.Split(dir, "/")...)
	}
	entries, err := os.ReadDir(filepath.Join(parts...))
	if err != nil {
		// An absent or unreadable directory has no README.
		return nil, nil
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() || entry.Type()&os.ModeSymlink != 0 {
			names = append(names, entry.Name())
		}
	}
	name := ReadmeName(names)
	if name == "" {
		return nil, nil
	}
	path := JoinPath(dir, name)
	bytes, ok, err := s.Read(ctx, path, maxBytes)
	if err != nil || !ok {
		return nil, err
	}
	return &FoundFile{Path: path, Bytes: bytes}, nil
}

// RemoteFileOptions are the request settings of a remote file source.
type RemoteFileOptions struct {
	// Timeout is the deadline of one request (DSH timeoutMs).
	Timeout time.Duration
	// Lifetime is cancellation that outlives one read, such as the owning
	// service's disposal; nil never cancels.
	Lifetime context.Context
	// Transport performs the requests; nil uses http.DefaultTransport. Go-only
	// (DSH reads through the global fetch).
	Transport http.RoundTripper
}

// FetchedBody is one HTTP answer: the body of a 2xx response (OK), or the
// status of any other.
type FetchedBody struct {
	OK     bool
	Bytes  []byte
	Status int
}

// maxRedirects bounds redirects followed within one origin, such as a renamed
// repository's raw files; a redirect to another origin is not followed.
const maxRedirects = 3

// origin is the WHATWG origin of an http(s) URL: scheme, lowercase host, and
// the port unless it is the scheme default.
func origin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host
}

func causeMessage(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err.Error()
	}
	return err.Error()
}

// FetchBody GETs a URL, following redirects within its origin, and reads the
// body up to maxBytes. It returns the body, or the status of a non-2xx
// response, including a redirect to another origin. It fails with a
// *DetailFailure `network` when no response arrives or the body fails,
// `too-large` over maxBytes, and with the cancellation cause when ctx or the
// options' lifetime is cancelled before a response arrives.
func FetchBody(ctx context.Context, target string, maxBytes int64, options RemoteFileOptions) (FetchedBody, error) {
	lifetime := options.Lifetime
	if lifetime == nil {
		lifetime = context.Background()
	}
	combined, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop := context.AfterFunc(lifetime, func() { cancel(context.Cause(lifetime)) })
	defer stop()
	if options.Timeout > 0 {
		var cancelTimeout context.CancelFunc
		combined, cancelTimeout = context.WithTimeout(combined, options.Timeout)
		defer cancelTimeout()
	}
	transport := options.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	first, err := url.Parse(target)
	if err != nil {
		return FetchedBody{}, NewDetailFailure(ReasonNetwork, fmt.Sprintf("Could not fetch %s: %s", target, err), err)
	}
	var response *http.Response
	current := target
	for hop := 0; hop <= maxRedirects; hop++ {
		request, err := http.NewRequestWithContext(combined, http.MethodGet, current, nil)
		if err == nil {
			response, err = client.Do(request)
		}
		if err != nil {
			// A cancelled read says nothing about the source, so it keeps the
			// caller's reason.
			if ctx.Err() != nil {
				return FetchedBody{}, context.Cause(ctx)
			}
			if lifetime.Err() != nil {
				return FetchedBody{}, context.Cause(lifetime)
			}
			return FetchedBody{}, NewDetailFailure(ReasonNetwork, fmt.Sprintf("Could not fetch %s: %s", current, causeMessage(err)), err)
		}
		location := ""
		if response.StatusCode >= 300 && response.StatusCode < 400 {
			location = response.Header.Get("Location")
		}
		if location == "" {
			break
		}
		base, _ := url.Parse(current)
		next, err := base.Parse(location)
		if err != nil || origin(next) != origin(first) {
			break
		}
		_ = response.Body.Close()
		current = next.String()
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return FetchedBody{OK: false, Status: response.StatusCode}, nil
	}
	declared, err := strconv.ParseFloat(response.Header.Get("Content-Length"), 64)
	if (err == nil && declared > float64(maxBytes)) || response.ContentLength > maxBytes {
		return FetchedBody{}, tooLarge(target, maxBytes)
	}
	bytes, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if int64(len(bytes)) > maxBytes {
		return FetchedBody{}, tooLarge(target, maxBytes)
	}
	if err != nil {
		return FetchedBody{}, NewDetailFailure(ReasonNetwork, fmt.Sprintf("Could not read %s: %s", target, causeMessage(err)), err)
	}
	if bytes == nil {
		bytes = []byte{}
	}
	return FetchedBody{OK: true, Bytes: bytes, Status: response.StatusCode}, nil
}

// NpmFileSources is every npm file CDN, in the default order (DSH
// NPM_FILE_SOURCES).
var NpmFileSources = []NpmFileSource{SourceJsdelivr, SourceUnpkg, SourceNpmmirror}

// NpmFileSourceOrder orders the configured npm file CDNs by a caller's
// preference: the preferred ones that are configured, in the preferred order,
// then the other configured ones in configured order. A preferred CDN that is
// not configured is not asked; names other than CDNs are ignored.
func NpmFileSourceOrder(configured []NpmFileSource, preferred []string) []NpmFileSource {
	var first []NpmFileSource
	for _, source := range configured {
		if slices.Contains(preferred, string(source)) {
			first = append(first, source)
		}
	}
	slices.SortStableFunc(first, func(a, b NpmFileSource) int {
		return slices.Index(preferred, string(a)) - slices.Index(preferred, string(b))
	})
	out := append([]NpmFileSource{}, first...)
	for _, source := range configured {
		if !slices.Contains(first, source) {
			out = append(out, source)
		}
	}
	return out
}

// EncodePath percent-encodes each segment of a `/`-separated path for a URL
// (encodeURIComponent per segment).
func EncodePath(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		segments[i] = EncodeURIComponent(segment)
	}
	return strings.Join(segments, "/")
}

// EncodeURIComponent is JavaScript's encodeURIComponent.
func EncodeURIComponent(value string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || strings.IndexByte("-_.!~*'()", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

var npmFileURLs = map[NpmFileSource]func(name, version, path string) string{
	SourceJsdelivr: func(name, version, path string) string {
		return "https://cdn.jsdelivr.net/npm/" + name + "@" + version + "/" + EncodePath(path)
	},
	SourceUnpkg: func(name, version, path string) string {
		return "https://unpkg.com/" + name + "@" + version + "/" + EncodePath(path)
	},
	SourceNpmmirror: func(name, version, path string) string {
		return "https://registry.npmmirror.com/" + name + "/" + version + "/files/" + EncodePath(path)
	},
}

type npmSource struct {
	name, version string
	sources       []NpmFileSource
	options       RemoteFileOptions
}

// NpmFiles is the files of one published npm package version, read from
// public file CDNs in order (never empty). A 404 from a CDN means the package
// does not contain the file; a network failure or another status asks the
// next CDN.
func NpmFiles(name, version string, sources []NpmFileSource, options RemoteFileOptions) DetailFiles {
	return &npmSource{name: name, version: version, sources: sources, options: options}
}

func (s *npmSource) Key() string { return "npm:" + s.name + "@" + s.version }

func (s *npmSource) Read(ctx context.Context, path string, maxBytes int64) ([]byte, bool, error) {
	var failures []string
	for _, source := range s.sources {
		target := npmFileURLs[source](s.name, s.version, path)
		body, err := FetchBody(ctx, target, maxBytes, s.options)
		if err != nil {
			failure, ok := AsDetailFailure(err)
			if !ok || failure.Reason != ReasonNetwork {
				return nil, false, err
			}
			failures = append(failures, failure.Message)
			continue
		}
		if body.OK {
			return body.Bytes, true, nil
		}
		if body.Status == 404 {
			return nil, false, nil
		}
		failures = append(failures, fmt.Sprintf("%s: HTTP %d", target, body.Status))
	}
	return nil, false, NewDetailFailure(ReasonNetwork, strings.Join(failures, "; "), nil)
}

func (s *npmSource) Readme(ctx context.Context, dir string, maxBytes int64) (*FoundFile, error) {
	return ReadmeByName(ctx, s.Read, dir, maxBytes, nil)
}
