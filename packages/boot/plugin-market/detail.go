// Port of DSH packages/boot/plugin-market/src/detail.ts.
//
// Plugin market entry detail documents: the package document
// ReadPackageDocument selects from the entry version's source, otherwise the
// README of the repository directory the entry or its package declares;
// cached reads and the images beside a read document.

package pluginmarket

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// RepositoryLocation is a repository directory whose README is the last
// detail source.
type RepositoryLocation struct {
	RepositoryRef
	// Directory is the package directory inside the repository, "" for its
	// root.
	Directory string
}

// DetailLocation is where one package's detail sources are.
type DetailLocation struct {
	// Files are the package's files, when they can be read (nil otherwise);
	// `locale/<language>.json` and the README are read from them.
	Files plugindetail.DetailFiles
	// Dir is the package directory inside Files, "" for its root.
	Dir string
	// Repository is read last, at its default branch; nil for none.
	Repository *RepositoryLocation
	// FromManifest reads the repository from the package's `package.json` in
	// Files instead (DSH `repository: 'manifest'`).
	FromManifest bool
}

// DetailLimits are the limits of detail documents and their images.
type DetailLimits struct {
	MaxDocumentBytes int64
	MaxImageBytes    int64
	// TTL is the lifetime of a read result, including a failure that a retry
	// would repeat.
	TTL time.Duration
}

// lastingFailures are failures that reading again within the TTL would
// repeat.
var lastingFailures = map[plugindetail.DetailFailureReason]bool{
	plugindetail.ReasonTooLarge: true, plugindetail.ReasonDenied: true, plugindetail.ReasonInvalid: true,
}

var (
	committishPattern = regexp.MustCompile(`#.*$`)
	gitPrefixPattern  = regexp.MustCompile(`^git\+`)
	gitlabPagePattern = regexp.MustCompile(`/-/.*$`)
	edgeSlashPattern  = regexp.MustCompile(`^/+|/+$`)
	dotGitPattern     = regexp.MustCompile(`\.git$`)
)

// RepositoryOf is the repository a URL or shorthand names: hosts npm knows
// by their owner and project, so a GitHub page such as `/o/r/tree/main/pkg`
// names `o/r`; other http(s) URLs by their path, without a GitLab `/-/` page
// suffix. ok=false for a gist, another protocol, or fewer than two path
// segments.
func RepositoryOf(url string) (RepositoryRef, bool) {
	// A committish such as `#semver:^1` names a revision, not the repository.
	declared := committishPattern.ReplaceAllString(url, "")
	if hosted, ok := hostedGitFromURL(declared); ok {
		if hosted.kind == "gist" {
			return RepositoryRef{}, false
		}
		user := "null"
		if hosted.user != nil {
			user = *hosted.user
		}
		project := user + "/" + hosted.project
		return RepositoryRef{Host: strings.ToLower(hosted.domain), Project: project, URL: "https://" + hosted.domain + "/" + project + ".git"}, true
	}
	address := gitPrefixPattern.ReplaceAllString(declared, "")
	parsed, ok := pmi.ParseWHATWGURL(address)
	if !ok {
		return RepositoryRef{}, false
	}
	project := dotGitPattern.ReplaceAllString(edgeSlashPattern.ReplaceAllString(gitlabPagePattern.ReplaceAllString(parsed.Pathname(), ""), ""), "")
	if (parsed.Protocol() != "https:" && parsed.Protocol() != "http:") || parsed.Username() != "" || parsed.Password() != "" ||
		len(strings.Split(project, "/")) < 2 {
		return RepositoryRef{}, false
	}
	return RepositoryRef{
		Host: strings.ToLower(parsed.Hostname()), Project: project, URL: parsed.Protocol() + "//" + parsed.Host() + "/" + project + ".git",
	}, true
}

// ManifestRepository parses a manifest `repository` string or object into
// the repository and directory its README is read from; nil when it names no
// repository RepositoryOf accepts. A `directory` that leaves the repository
// is dropped.
func ManifestRepository(value any) *RepositoryLocation {
	object, isObject := value.(map[string]any)
	declared := value
	if isObject {
		declared = object["url"]
	} else if _, isArray := value.([]any); isArray {
		declared = nil
	}
	text, ok := declared.(string)
	if !ok {
		return nil
	}
	repository, ok := RepositoryOf(text)
	if !ok {
		return nil
	}
	directory := ""
	if isObject {
		if declaredDirectory, ok := object["directory"].(string); ok {
			directory, _ = normalizedDirectory(declaredDirectory)
		}
	}
	return &RepositoryLocation{RepositoryRef: repository, Directory: directory}
}

// normalizedDirectory is a `/`-separated directory without empty, `.`, or
// `..` segments; ok=false for one that leaves its root.
func normalizedDirectory(directory string) (string, bool) {
	normalized := strings.TrimRight(path.Clean(strings.ReplaceAll(directory, `\`, "/")), "/")
	if normalized == "." || normalized == "" {
		return "", true
	}
	if normalized == ".." || strings.HasPrefix(normalized, "../") || path.IsAbs(normalized) {
		return "", false
	}
	return normalized, true
}

// detailDocument is a read document and the files its images resolve
// against.
type detailDocument struct {
	files plugindetail.DetailFiles
	// path is the path of the document inside files.
	path string
	// usedAt is when a read returned the document or an image beside it was
	// served last.
	usedAt time.Time
}

// cachedRead is the document, or a failure that reading again would repeat.
type cachedRead struct {
	value     PluginDetail
	failure   error
	expiresAt time.Time
}

// pendingRead is one shared read in flight.
type pendingRead struct {
	done  chan struct{}
	value PluginDetail
	err   error
}

// DetailImage is one image beside a read document.
type DetailImage = plugindetail.DetailImage

// DetailReader reads and caches detail documents for one service.
type DetailReader struct {
	limits       DetailLimits
	repositories RepositoryFileOptions
	now          func() time.Time

	mu        sync.Mutex
	results   map[string]cachedRead
	pending   map[string]*pendingRead
	documents map[string]*detailDocument
}

// NewDetailReader reads with the document and image sizes and result
// lifetime of limits, and the single-file API, clone, and request settings of
// repository reads.
func NewDetailReader(limits DetailLimits, repositories RepositoryFileOptions) *DetailReader {
	return &DetailReader{
		limits: limits, repositories: repositories, now: time.Now,
		results: map[string]cachedRead{}, pending: map[string]*pendingRead{}, documents: map[string]*detailDocument{},
	}
}

func (r *DetailReader) lifetime() context.Context {
	if r.repositories.Lifetime != nil {
		return r.repositories.Lifetime
	}
	return context.Background()
}

// Read reads a package's detail document, sharing concurrent reads and
// reusing a result, or a failure that reading again would repeat, for the
// TTL. languages is the chain from LanguageChain; refresh reads again instead
// of reusing a cached result. It fails with a *DetailFailure when a source
// that should provide a document cannot be read.
func (r *DetailReader) Read(location DetailLocation, languages []string, refresh bool) (PluginDetail, error) {
	repositoryKey := ""
	if location.FromManifest {
		repositoryKey = "manifest"
	} else if location.Repository != nil {
		repositoryKey = location.Repository.URL + ":" + location.Repository.Directory
	}
	filesKey := ""
	if location.Files != nil {
		filesKey = location.Files.Key()
	}
	if languages == nil {
		languages = []string{}
	}
	encoded, _ := json.Marshal([]any{filesKey, location.Dir, repositoryKey, languages})
	key := string(encoded)
	r.mu.Lock()
	cached, ok := r.results[key]
	if !refresh && ok && cached.expiresAt.After(r.now()) {
		if cached.failure != nil {
			r.mu.Unlock()
			return PluginDetail{}, cached.failure
		}
		if cached.value.Status == "found" {
			r.useLocked(cached.value.Document)
		}
		r.mu.Unlock()
		return cached.value, nil
	}
	pending := r.pending[key]
	if pending == nil {
		pending = &pendingRead{done: make(chan struct{})}
		r.pending[key] = pending
		go func() {
			value, err := r.resolve(location, languages, r.lifetime())
			r.mu.Lock()
			if err == nil {
				r.rememberLocked(key, cachedRead{value: value, expiresAt: r.now().Add(r.limits.TTL)})
			} else if failure, ok := plugindetail.AsDetailFailure(err); ok && lastingFailures[failure.Reason] {
				r.rememberLocked(key, cachedRead{failure: err, expiresAt: r.now().Add(r.limits.TTL)})
			}
			delete(r.pending, key)
			pending.value, pending.err = value, err
			r.mu.Unlock()
			close(pending.done)
		}()
	}
	r.mu.Unlock()
	<-pending.done
	return pending.value, pending.err
}

// Image reads an image beside a document. id is the document id a detail
// read returned; authored is the image destination as the document writes
// it. It returns nil for an unknown document, a path outside its root, an
// unsupported image type, or a missing file, and fails with a *DetailFailure
// when the source fails or the image exceeds the image limit.
func (r *DetailReader) Image(id, authored string) (*DetailImage, error) {
	r.mu.Lock()
	document := r.useLocked(id)
	r.mu.Unlock()
	if document == nil {
		return nil, nil
	}
	image := plugindetail.ResolveDetailImage(document.path, authored)
	if image == nil {
		return nil, nil
	}
	// A request the browser abandons still completes, so a cancelled image
	// never interrupts a shared clone.
	bytes, ok, err := document.files.Read(r.lifetime(), image.Path, r.limits.MaxImageBytes)
	if err != nil || !ok {
		return nil, err
	}
	return &DetailImage{Bytes: bytes, MediaType: image.MediaType}, nil
}

// useLocked marks a document used and forgets documents unused for the TTL,
// so ids live as long as a read or an image request returns them.
func (r *DetailReader) useLocked(id string) *detailDocument {
	now := r.now()
	for known, document := range r.documents {
		if now.Sub(document.usedAt) > r.limits.TTL {
			delete(r.documents, known)
		}
	}
	document := r.documents[id]
	if document != nil {
		document.usedAt = now
	}
	return document
}

// rememberLocked caches a read and drops expired ones.
func (r *DetailReader) rememberLocked(key string, read cachedRead) {
	now := r.now()
	for cachedKey, cached := range r.results {
		if !cached.expiresAt.After(now) {
			delete(r.results, cachedKey)
		}
	}
	r.results[key] = read
}

func (r *DetailReader) resolve(location DetailLocation, languages []string, ctx context.Context) (PluginDetail, error) {
	files, dir := location.Files, location.Dir
	repository := location.Repository
	if location.FromManifest {
		repository = nil
	}
	if files != nil {
		document, err := plugindetail.ReadPackageDocument(ctx, files, dir, languages, r.limits.MaxDocumentBytes)
		if err != nil {
			return PluginDetail{}, err
		}
		if document != nil {
			return r.found(document.Origin, files, document.Path, document.Markdown), nil
		}
		if location.FromManifest {
			repository, err = r.manifestRepositoryOf(ctx, files, dir)
			if err != nil {
				return PluginDetail{}, err
			}
		}
	}
	if repository == nil {
		return noDetail, nil
	}
	source := RepositoryFiles(repository.RepositoryRef, "", r.repositories)
	readme, err := source.Readme(ctx, repository.Directory, r.limits.MaxDocumentBytes)
	if err != nil {
		return PluginDetail{}, err
	}
	if readme == nil {
		return noDetail, nil
	}
	return r.found("repository", source, readme.Path, plugindetail.MarkdownOf(readme.Bytes)), nil
}

func (r *DetailReader) manifestRepositoryOf(ctx context.Context, files plugindetail.DetailFiles, dir string) (*RepositoryLocation, error) {
	bytes, ok, err := files.Read(ctx, plugindetail.JoinPath(dir, "package.json"), r.limits.MaxDocumentBytes)
	if err != nil || !ok {
		return nil, err
	}
	var manifest any
	if err := json.Unmarshal(bytes, &manifest); err != nil {
		// A manifest the package manager accepted parses; an unreadable one
		// names no repository to read.
		return nil, nil
	}
	object, _ := manifest.(map[string]any)
	if object == nil {
		return nil, nil
	}
	return ManifestRepository(object["repository"]), nil
}

func (r *DetailReader) found(origin PluginDetailOrigin, files plugindetail.DetailFiles, path, markdown string) PluginDetail {
	sum := sha256.Sum256([]byte(files.Key() + "\x00" + path))
	document := hex.EncodeToString(sum[:])[:32]
	r.mu.Lock()
	r.documents[document] = &detailDocument{files: files, path: path, usedAt: r.now()}
	r.useLocked(document)
	r.mu.Unlock()
	return PluginDetail{Status: "found", Origin: origin, Markdown: &markdown, Document: document}
}
