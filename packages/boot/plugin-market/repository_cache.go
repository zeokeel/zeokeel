// Port of DSH packages/boot/plugin-market/src/repository-cache.ts.
//
// Cached partial clones for Git market indexes and plugin detail documents.
// Each repository is a bare repository fetched with depth 1 and without file
// contents. Git downloads a file's contents when it is read. No working tree
// is created, so no checkout filter, hook, LFS download, or symbolic link
// takes effect. Once a read starts under the lock, failure or cancellation
// deletes the repository, except when an individual file exceeds its read
// limit.

package pluginmarket

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
	atomicwrite "github.com/zeokeel/zeokeel/packages/util/atomic-write"
	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// operationCommands is the number of Git deadlines one operation's lock
// waits for: an operation runs at most a fetch, its SSH retry, and a file
// read that contact the remote, each bounded by the deadline, plus short
// local commands.
const operationCommands = 5

// RepositoryCacheOptions are the limits, location, and transports of the
// clone cache.
type RepositoryCacheOptions struct {
	// Dir holds bare repositories keyed by repository URL and read policy.
	Dir string
	// MaxRepositoryBytes is the largest amount one command adds to a
	// repository; a command that adds more is stopped and the repository
	// deleted.
	MaxRepositoryBytes int64
	// MaxCacheBytes is the largest total size; least recently used
	// repositories are deleted after a fetch until the cache fits.
	MaxCacheBytes int64
	// Timeout is the deadline of one Git command and of one anonymous
	// accessibility check.
	Timeout time.Duration
	// TTL is how long a detail repository's default-branch commit and
	// anonymous accessibility are reused.
	TTL time.Duration
	// Transports are allowed for detail reads. Index reads allow HTTPS and
	// SSH. Git URL rewrites still apply.
	Transports []string
	// Lifetime is the disposal of the owning service; its cause is the
	// cancellation reason.
	Lifetime context.Context
	// SizePoll is the interval between size checks of a repository while Git
	// fetches into it.
	SizePoll time.Duration
	// Transport performs the accessibility checks; nil uses
	// http.DefaultTransport. Go-only (DSH reads through the global fetch).
	Transport http.RoundTripper
}

// networkFailure is output that names a connection failure or a timeout
// rather than a refusal by the server.
var networkFailure = regexp.MustCompile(`(?i)` + strings.Join([]string{
	"Could not resolve host", "Failed to connect", "Connection (?:refused|reset)", "timed out", "Network is unreachable", "SSL", "TLS",
}, "|"))

// gitPolicy is the read policy of a repository directory.
type gitPolicy string

const (
	policyDetail gitPolicy = "detail"
	policyIndex  gitPolicy = "index"
)

type gitDirectory struct {
	dir    string
	policy gitPolicy
}

type cachedRepository struct {
	gitDirectory
	url string
}

// gitRef is the remote HEAD (kind head), a branch, or a commit.
type gitRef struct {
	kind string
	name string
}

// gitResult is one Git command's outcome.
type gitResult struct {
	stdout []byte
	failed bool
	// overflowed is output that exceeded the command's buffer.
	overflowed bool
	// diagnostic is how the command ended, such as its exit code or the
	// deadline it passed, followed by its error output.
	diagnostic string
}

// fileTooLarge is a file over the size its read accepts; the clone itself
// stays usable.
type fileTooLarge struct{ *plugindetail.DetailFailure }

// Unwrap exposes the DetailFailure.
func (e *fileTooLarge) Unwrap() error { return e.DetailFailure }

func newFileTooLarge(path string, maxBytes int64) *fileTooLarge {
	return &fileTooLarge{plugindetail.NewDetailFailure(plugindetail.ReasonTooLarge, fmt.Sprintf("%s exceeds %d bytes", path, maxBytes), nil)}
}

// remoteFailureOf is the failure of a Git command that contacts the remote:
// `network` for a timeout or a connection failure, otherwise `denied`.
func remoteFailureOf(result gitResult, label string) *plugindetail.DetailFailure {
	reason := plugindetail.ReasonDenied
	if networkFailure.MatchString(result.diagnostic) {
		reason = plugindetail.ReasonNetwork
	}
	return plugindetail.NewDetailFailure(reason, label+": "+result.diagnostic, nil)
}

var httpSchemePattern = regexp.MustCompile(`(?i)^https?:`)

// sshURLOf is the SSH form of an http(s) repository URL:
// `ssh://git@<host>/<path>` on SSH's default port; "" for another scheme, or
// a URL with credentials or a query.
func sshURLOf(url string) string {
	if !httpSchemePattern.MatchString(url) {
		return ""
	}
	parsed, ok := pmi.ParseWHATWGURL(url)
	if !ok || parsed.Username() != "" || parsed.Password() != "" || parsed.Search() != "" {
		return ""
	}
	return "ssh://git@" + parsed.Hostname() + parsed.Pathname()
}

// expiring is a value reused until it expires.
type expiring[T any] struct {
	value     T
	expiresAt time.Time
}

// sizeOf is the total size of the regular files below path.
func sizeOf(path string) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	return total, err
}

// stagingPrefix names staging directories that an initialization in
// progress owns; an older one was left by a stopped process.
const stagingPrefix = ".init-"

// gitEnv is the environment of every Git command: the scrubbed parent
// environment without Git overrides such as `GIT_DIR`, which a hook that
// launched DSH can leave, and without prompts or LFS downloads.
func gitEnv() map[string]string {
	env := map[string]string{}
	for name, value := range subprocess.ScrubbedParentEnv() {
		if !strings.HasPrefix(name, "GIT_") || name == "GIT_SSH" || name == "GIT_SSH_COMMAND" {
			env[name] = value
		}
	}
	// A user's own ssh program keeps precedence; the default only keeps ssh
	// from waiting for a prompt.
	_, hasSSH := env["GIT_SSH"]
	_, hasSSHCommand := env["GIT_SSH_COMMAND"]
	if !hasSSH && !hasSSHCommand {
		env["GIT_SSH_COMMAND"] = "ssh -o BatchMode=yes"
	}
	for name, value := range map[string]string{
		"LC_ALL": "C", "GIT_TERMINAL_PROMPT": "0", "GIT_ASKPASS": "", "SSH_ASKPASS": "", "SSH_ASKPASS_REQUIRE": "never",
		"GCM_INTERACTIVE": "never", "GIT_LFS_SKIP_SMUDGE": "1", "GIT_LITERAL_PATHSPECS": "1",
	} {
		env[name] = value
	}
	return env
}

// withFileLock is atomicwrite.WithFileLock; tests observe it.
var withFileLock = func(ctx context.Context, path string, operation func() (struct{}, error), wait time.Duration) error {
	_, err := atomicwrite.WithFileLock(ctx, path, operation, atomicwrite.WaitFor(wait))
	return err
}

// visibilityCheck is one shared accessibility check in flight.
type visibilityCheck struct {
	done   chan struct{}
	public bool
	err    error
}

// RepositoryCache is the partial clones of index and detail repositories
// under one size budget, owned by one service.
type RepositoryCache struct {
	options RepositoryCacheOptions
	now     func() time.Time

	mu    sync.Mutex
	locks map[string]chan struct{}
	heads map[string]expiring[string]
	// gitStarts is whether `git --version` has succeeded. A missing Git is
	// checked this way before any operation, because Windows reports a
	// missing command as an ordinary exit code that would otherwise read as
	// a refused fetch.
	gitStarts  bool
	visibility map[string]expiring[bool]
	checks     map[string]*visibilityCheck
	running    map[chan struct{}]bool
}

// NewRepositoryCache owns clones with the location, limits, deadline,
// transports, and lifetime of options.
func NewRepositoryCache(options RepositoryCacheOptions) *RepositoryCache {
	if options.Lifetime == nil {
		options.Lifetime = context.Background()
	}
	return &RepositoryCache{
		options: options, now: time.Now,
		locks: map[string]chan struct{}{}, heads: map[string]expiring[string]{},
		visibility: map[string]expiring[bool]{}, checks: map[string]*visibilityCheck{}, running: map[chan struct{}]bool{},
	}
}

// IsPublic reports whether a repository's smart HTTP endpoint answers
// without credentials, which makes a missing single-file API answer
// authoritative. The request carries no user configuration, credential
// helper, or `.netrc` entry; concurrent checks of one repository share it,
// and its answer is reused for the TTL. It is true for a 2xx answer, false
// for 401, 403, 404, or a redirect, which hosts send for a private
// repository, and fails with a *DetailFailure `network` when the host cannot
// be reached or answers another status.
func (c *RepositoryCache) IsPublic(url string) (bool, error) {
	c.mu.Lock()
	if cached, ok := c.visibility[url]; ok && cached.expiresAt.After(c.now()) {
		c.mu.Unlock()
		return cached.value, nil
	}
	pending := c.checks[url]
	if pending == nil {
		pending = &visibilityCheck{done: make(chan struct{})}
		c.checks[url] = pending
		go func() {
			public, err := c.check(url)
			c.mu.Lock()
			delete(c.checks, url)
			c.mu.Unlock()
			pending.public, pending.err = public, err
			close(pending.done)
		}()
	}
	c.mu.Unlock()
	<-pending.done
	return pending.public, pending.err
}

func (c *RepositoryCache) check(url string) (bool, error) {
	endpoint := url + "/info/refs?service=git-upload-pack"
	ctx, cancel := context.WithTimeout(c.options.Lifetime, c.options.Timeout)
	defer cancel()
	transport := c.options.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	var response *http.Response
	if err == nil {
		response, err = client.Do(request)
	}
	if err != nil {
		message := causeMessage(err)
		if ctx.Err() != nil {
			message = context.Cause(ctx).Error()
		}
		return false, plugindetail.NewDetailFailure(plugindetail.ReasonNetwork, "Could not reach "+endpoint+": "+message, err)
	}
	_ = response.Body.Close()
	status := response.StatusCode
	ok := status >= 200 && status <= 299
	if !ok && status != 401 && status != 403 && status != 404 && (status < 300 || status > 399) {
		return false, plugindetail.NewDetailFailure(plugindetail.ReasonNetwork, fmt.Sprintf("%s answered HTTP %d", endpoint, status), nil)
	}
	c.mu.Lock()
	c.visibility[url] = expiring[bool]{value: ok, expiresAt: c.now().Add(c.options.TTL)}
	c.mu.Unlock()
	return ok, nil
}

// Read reads one regular file of a repository at a full commit id, or at the
// default branch for commit "". It returns ok=false when the commit has no
// regular file at path, and fails with a *DetailFailure when Git cannot
// fetch the commit, the repository grows past its limit, or the file exceeds
// maxBytes.
func (c *RepositoryCache) Read(ctx context.Context, url, commit, path string, maxBytes int64) ([]byte, bool, error) {
	ref := gitRef{kind: "head"}
	if commit != "" {
		ref = gitRef{kind: "commit", name: commit}
	}
	return c.readFile(ctx, url, policyDetail, ref, path, maxBytes)
}

var fullLowerCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// ReadIndex reads an index file from a clone isolated from detail reads. A
// branch or remote HEAD is fetched on every call. The read rejects HTTPS
// redirects and does not retry with another remote. ref is a validated
// branch name, full lower-case SHA-1 commit id, or "" for remote HEAD.
func (c *RepositoryCache) ReadIndex(ctx context.Context, url, ref, path string, maxBytes int64) ([]byte, bool, error) {
	target := gitRef{kind: "head"}
	if ref != "" {
		if fullLowerCommit.MatchString(ref) {
			target = gitRef{kind: "commit", name: ref}
		} else {
			target = gitRef{kind: "branch", name: ref}
		}
	}
	return c.readFile(ctx, url, policyIndex, target, path, maxBytes)
}

func (c *RepositoryCache) readFile(ctx context.Context, url string, policy gitPolicy, ref gitRef, path string, maxBytes int64) ([]byte, bool, error) {
	var content []byte
	var found bool
	err := c.locked(ctx, url, policy, func(signal context.Context, repository cachedRepository) error {
		resolved, err := c.commit(signal, repository, ref)
		if err != nil {
			return err
		}
		files, err := c.files(signal, repository, resolved, &path)
		if err != nil {
			return err
		}
		blob, ok := files.byPath[path]
		if !ok {
			return nil
		}
		content, err = c.blob(signal, repository, blob, path, maxBytes)
		found = err == nil
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return content, found, nil
}

// Readme reads the README of a repository directory ("" for the root) at a
// full commit id, or at the default branch for commit "": `README.md`,
// `README.markdown`, or `README` in any letter case; nil when the directory
// has none.
func (c *RepositoryCache) Readme(ctx context.Context, url, commit, dir string, maxBytes int64) (*plugindetail.FoundFile, error) {
	var found *plugindetail.FoundFile
	err := c.locked(ctx, url, policyDetail, func(signal context.Context, repository cachedRepository) error {
		ref := gitRef{kind: "head"}
		if commit != "" {
			ref = gitRef{kind: "commit", name: commit}
		}
		resolved, err := c.commit(signal, repository, ref)
		if err != nil {
			return err
		}
		prefix := ""
		var tree *string
		if dir != "" {
			prefix = dir + "/"
			tree = &prefix
		}
		files, err := c.files(signal, repository, resolved, tree)
		if err != nil {
			return err
		}
		names := make([]string, len(files.order))
		for i, path := range files.order {
			names[i] = strings.TrimPrefix(path, prefix)
		}
		name := plugindetail.ReadmeName(names)
		if name == "" {
			return nil
		}
		path := prefix + name
		content, err := c.blob(signal, repository, files.byPath[path], path, maxBytes)
		if err != nil {
			return err
		}
		found = &plugindetail.FoundFile{Path: path, Bytes: content}
		return nil
	})
	return found, err
}

// Settled waits for queued and running operations to settle and release
// their locks.
func (c *RepositoryCache) Settled() {
	c.mu.Lock()
	running := make([]chan struct{}, 0, len(c.running))
	for done := range c.running {
		running = append(running, done)
	}
	c.mu.Unlock()
	for _, done := range running {
		<-done
	}
}

// mergedSignal is cancelled with the cause of ctx or of the lifetime.
func (c *RepositoryCache) mergedSignal(ctx context.Context) (context.Context, context.CancelFunc) {
	merged, cancel := context.WithCancelCause(ctx)
	// AfterFunc runs in its own goroutine; an already-ended lifetime cancels
	// at once, as DSH's `AbortSignal.any` does.
	if c.options.Lifetime.Err() != nil {
		cancel(context.Cause(c.options.Lifetime))
	}
	stop := context.AfterFunc(c.options.Lifetime, func() { cancel(context.Cause(c.options.Lifetime)) })
	return merged, func() {
		stop()
		cancel(nil)
	}
}

// locked serializes operations on one repository, so a fetch and the reads
// after it never interleave, and deletes the repository when a read holding
// the lock fails or is cancelled for any reason but a file over its read's
// size.
func (c *RepositoryCache) locked(ctx context.Context, url string, policy gitPolicy,
	operation func(signal context.Context, repository cachedRepository) error) error {
	key := url
	if policy == policyIndex {
		key = "index\x00" + url
	}
	sum := sha256.Sum256([]byte(key))
	dir := filepath.Join(c.options.Dir, hex.EncodeToString(sum[:])[:24])
	cancellation, cancel := c.mergedSignal(ctx)
	defer cancel()
	return c.serialized(dir, cancellation, func() error {
		err := operation(cancellation, cachedRepository{gitDirectory: gitDirectory{dir: dir, policy: policy}, url: url})
		if err != nil {
			var tooLarge *fileTooLarge
			if !errors.As(err, &tooLarge) {
				_ = os.RemoveAll(dir)
			}
		}
		return err
	})
}

// enqueue takes the next turn on a repository directory: the previous
// operation's completion and this operation's own completion signal.
func (c *RepositoryCache) enqueue(repository string) (previous, done chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous = c.locks[repository]
	done = make(chan struct{})
	c.locks[repository] = done
	c.running[done] = true
	return previous, done
}

// release ends a turn once this operation and its predecessor ended: a
// cancelled waiter can settle before its predecessor, and the queue still
// belongs to that predecessor.
func (c *RepositoryCache) release(repository string, previous, done chan struct{}) {
	go func() {
		if previous != nil {
			<-previous
		}
		c.mu.Lock()
		if c.locks[repository] == done {
			delete(c.locks, repository)
		}
		delete(c.running, done)
		c.mu.Unlock()
		close(done)
	}()
}

// serialized runs an operation after every earlier operation on the same
// repository directory has ended, in this service and in other processes
// that share the cache directory, such as Web and Desktop on one profile.
func (c *RepositoryCache) serialized(repository string, signal context.Context, operation func() error) error {
	previous, done := c.enqueue(repository)
	return c.runTurn(repository, signal, previous, done, operation)
}

func (c *RepositoryCache) runTurn(repository string, signal context.Context, previous, done chan struct{}, operation func() error) error {
	defer c.release(repository, previous, done)
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	if previous != nil {
		select {
		case <-previous:
		case <-signal.Done():
			return context.Cause(signal)
		}
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	if err := os.MkdirAll(c.options.Dir, 0o755); err != nil {
		return err
	}
	// An operation runs at most this many Git commands, each bounded by the
	// Git deadline.
	return withFileLock(signal, repository, func() (struct{}, error) { return struct{}{}, operation() },
		operationCommands*c.options.Timeout)
}

// commit resolves and records a commit before reads that could download
// missing objects.
func (c *RepositoryCache) commit(signal context.Context, repository cachedRepository, ref gitRef) (string, error) {
	dir, url, policy := repository.dir, repository.url, repository.policy
	c.mu.Lock()
	starts := c.gitStarts
	c.mu.Unlock()
	if !starts {
		// `git version <release>` is one short line.
		if _, err := c.run(signal, gitDirectory{dir: c.options.Dir, policy: policy}, []string{"--version"}, 1024); err != nil {
			if signal.Err() != nil {
				return "", err
			}
			return "", plugindetail.NewDetailFailure(plugindetail.ReasonGitUnavailable, err.Error(), err)
		}
		c.mu.Lock()
		c.gitStarts = true
		c.mu.Unlock()
	}
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		// A repository appears complete or not at all: it is initialized
		// beside its final name, then renamed.
		stagingDir, err := os.MkdirTemp(c.options.Dir, stagingPrefix)
		if err != nil {
			return "", err
		}
		err = func() error {
			defer os.RemoveAll(stagingDir)
			staging := gitDirectory{dir: stagingDir, policy: policy}
			if _, err := c.run(signal, staging, []string{"init", "--quiet", "--bare", "--template="}, 0); err != nil {
				return err
			}
			for _, setting := range [][2]string{{"remote.origin.url", url}, {"remote.origin.promisor", "true"}, {"remote.origin.partialclonefilter", "blob:none"}} {
				if _, err := c.run(signal, staging, []string{"config", setting[0], setting[1]}, 0); err != nil {
					return err
				}
			}
			return os.Rename(stagingDir, dir)
		}()
		if err != nil {
			return "", err
		}
	}
	now := c.now()
	if err := os.Chtimes(dir, now, now); err != nil {
		return "", err
	}
	// An object lookup would fetch a missing commit lazily from the promisor
	// remote, without the size watch; a ref written after a completed fetch
	// records the commit instead, and eviction removes it with the
	// repository.
	detailHead := policy == policyDetail && ref.kind == "head"
	known := ""
	if ref.kind == "commit" {
		known = ref.name
	} else if detailHead {
		c.mu.Lock()
		if head, ok := c.heads[url]; ok && head.expiresAt.After(c.now()) {
			known = head.value
		}
		c.mu.Unlock()
	}
	if known != "" {
		result, err := c.git(signal, repository.gitDirectory, []string{"show-ref", "--verify", "--quiet", "refs/dsh/" + known}, nil, 0)
		if err != nil {
			return "", err
		}
		if !result.failed {
			return known, nil
		}
	}
	target := "HEAD"
	switch ref.kind {
	case "branch":
		target = "refs/heads/" + ref.name
	case "commit":
		target = ref.name
	}
	if err := c.fetch(signal, repository, target); err != nil {
		return "", err
	}
	fetched := ""
	if ref.kind == "commit" {
		fetched = ref.name
	} else {
		output, err := c.run(signal, repository.gitDirectory, []string{"rev-parse", "FETCH_HEAD"}, 0)
		if err != nil {
			return "", err
		}
		fetched = strings.TrimSpace(string(output))
	}
	if _, err := c.run(signal, repository.gitDirectory, []string{"update-ref", "refs/dsh/" + fetched, fetched}, 0); err != nil {
		return "", err
	}
	if detailHead {
		c.mu.Lock()
		c.heads[url] = expiring[string]{value: fetched, expiresAt: c.now().Add(c.options.TTL)}
		c.mu.Unlock()
	}
	return fetched, nil
}

// fetch fetches one commit without file contents. A detail clone that Git
// refuses over HTTP(S) retries and retains the SSH form of its remote. A
// failed SSH retry reports both failures unless the repository exceeded its
// size limit.
func (c *RepositoryCache) fetch(signal context.Context, repository cachedRepository, target string) error {
	args := []string{"fetch", "--quiet", "--depth", "1", "--filter=blob:none", "--no-tags", "--", "origin", target}
	// The remote is the URL this cache wrote or its SSH form; 64 KiB holds
	// any such URL.
	output, err := c.run(signal, repository.gitDirectory, []string{"config", "remote.origin.url"}, 64*1024)
	if err != nil {
		return err
	}
	remote := strings.TrimSpace(string(output))
	if _, err := c.watched(signal, repository, remote, args, remote+": git fetch", 0); err != nil {
		if repository.policy == policyIndex {
			return err
		}
		ssh := sshURLOf(remote)
		failure, isFailure := err.(*plugindetail.DetailFailure)
		if ssh == "" || !isFailure || failure.Reason != plugindetail.ReasonDenied {
			return err
		}
		if _, err := c.run(signal, repository.gitDirectory, []string{"config", "remote.origin.url", ssh}, 0); err != nil {
			return err
		}
		if _, sshErr := c.watched(signal, repository, ssh, args, ssh+": git fetch", 0); sshErr != nil {
			sshFailure, ok := sshErr.(*plugindetail.DetailFailure)
			if !ok || sshFailure.Reason == plugindetail.ReasonTooLarge {
				return sshErr
			}
			reason := plugindetail.ReasonDenied
			if sshFailure.Reason == plugindetail.ReasonNetwork {
				reason = plugindetail.ReasonNetwork
			}
			return plugindetail.NewDetailFailure(reason, failure.Message+"\n"+sshFailure.Message, sshFailure)
		}
	}
	return c.evict(repository.dir)
}

// watched runs a Git command that may download objects, stopping it when the
// repository grows past its limit during or by the command; the caller's
// lock then deletes the repository. maxBuffer 0 is the repository limit.
func (c *RepositoryCache) watched(signal context.Context, repository cachedRepository, url string, args []string, label string,
	maxBuffer int64) (gitResult, error) {
	limit := c.options.MaxRepositoryBytes
	// The limit applies to what one command adds, so a clone that earlier
	// reads filled stays usable.
	before, err := sizeOf(repository.dir)
	if err != nil {
		return gitResult{}, err
	}
	oversized, stopOversized := context.WithCancel(context.Background())
	defer stopOversized()
	ticker := time.NewTicker(c.options.SizePoll)
	tickerDone := make(chan struct{})
	go func() {
		for {
			select {
			case <-ticker.C:
				// A walk that races Git renaming or deleting a file measures
				// again on the next tick.
				if size, err := sizeOf(repository.dir); err == nil && size-before > limit {
					stopOversized()
				}
			case <-tickerDone:
				return
			}
		}
	}()
	result, err := c.git(signal, repository.gitDirectory, args, oversized, maxBuffer)
	ticker.Stop()
	close(tickerDone)
	if err != nil {
		return gitResult{}, err
	}
	grown := oversized.Err() != nil
	if !grown && !result.failed {
		size, err := sizeOf(repository.dir)
		if err != nil {
			return gitResult{}, err
		}
		grown = size-before > limit
	}
	if grown {
		return gitResult{}, plugindetail.NewDetailFailure(plugindetail.ReasonTooLarge,
			fmt.Sprintf("%s: one fetch adds more than %d bytes", url, limit), nil)
	}
	if result.failed && !result.overflowed {
		return gitResult{}, remoteFailureOf(result, label)
	}
	return result, nil
}

// evictionEntry is one measured cache entry.
type evictionEntry struct {
	path string
	size int64
	used time.Time
}

// evict deletes least recently used repositories until the cache fits, kept
// last, and staging directories older than the Git deadline. Each deletion
// is queued behind the operations on its repository and not awaited, because
// the caller holds the lock of kept and another repository's queued
// operation may be waiting to evict kept.
func (c *RepositoryCache) evict(kept string) error {
	now := c.now()
	listing, err := os.ReadDir(c.options.Dir)
	if err != nil {
		return err
	}
	var entries []evictionEntry
	for _, entry := range listing {
		// An entry that cannot be measured or removed, usually because another
		// operation deleted it while it was measured, stays out of this pass,
		// which leaves it on disk for the next eviction to retry.
		if measured, ok := c.measure(filepath.Join(c.options.Dir, entry.Name()), entry, now); ok {
			entries = append(entries, measured)
		}
	}
	var total int64
	for _, entry := range entries {
		total += entry.size
	}
	// The repository in use goes last: it is deleted only when it alone
	// exceeds the cache, after its operation ends.
	slices.SortStableFunc(entries, func(a, b evictionEntry) int {
		aKept, bKept := a.path == kept, b.path == kept
		if aKept != bKept {
			if aKept {
				return 1
			}
			return -1
		}
		return a.used.Compare(b.used)
	})
	for _, entry := range entries {
		if total <= c.options.MaxCacheBytes {
			return nil
		}
		path := entry.path
		previous, done := c.enqueue(path)
		go func() {
			// A failed eviction leaves the entry for the next size check.
			_ = c.runTurn(path, c.options.Lifetime, previous, done, func() error { return os.RemoveAll(path) })
		}()
		total -= entry.size
	}
	return nil
}

// measure measures one cache entry for eviction, deleting a staging
// directory older than the Git deadline. ok=false for a staging directory, a
// non-directory, or an entry that cannot be measured.
func (c *RepositoryCache) measure(path string, entry fs.DirEntry, now time.Time) (evictionEntry, bool) {
	info, err := os.Stat(path)
	if err != nil {
		return evictionEntry{}, false
	}
	used := info.ModTime()
	if strings.HasPrefix(entry.Name(), stagingPrefix) {
		if now.Sub(used) > c.options.Timeout {
			_ = os.RemoveAll(path)
		}
		return evictionEntry{}, false
	}
	if !entry.IsDir() {
		return evictionEntry{}, false
	}
	size, err := sizeOf(path)
	if err != nil {
		return evictionEntry{}, false
	}
	return evictionEntry{path: path, size: size, used: used}, true
}

// treeFiles are regular files with their blob ids, in listing order.
type treeFiles struct {
	order  []string
	byPath map[string]string
}

var treeEntryPattern = regexp.MustCompile(`(?s)^100(?:644|755) blob ([0-9a-f]+)\t(.+)$`)

// files lists the regular files directly below a tree path, or the file at a
// path, with their blob ids; listing reads only trees, so it fetches no file
// contents.
func (c *RepositoryCache) files(signal context.Context, repository cachedRepository, commit string, path *string) (treeFiles, error) {
	args := []string{"ls-tree", "-z", commit}
	if path != nil {
		args = append(args, "--", *path)
	}
	output, err := c.run(signal, repository.gitDirectory, args, 0)
	if err != nil {
		return treeFiles{}, err
	}
	files := treeFiles{byPath: map[string]string{}}
	for _, line := range strings.Split(string(output), "\x00") {
		// Symbolic links (120000), submodules (160000), and trees are not
		// files.
		if fields := treeEntryPattern.FindStringSubmatch(line); fields != nil {
			if _, seen := files.byPath[fields[2]]; !seen {
				files.order = append(files.order, fields[2])
			}
			files.byPath[fields[2]] = fields[1]
		}
	}
	return files, nil
}

// blob reads a blob, fetching its contents under the repository size limit
// when the clone does not hold them yet.
func (c *RepositoryCache) blob(signal context.Context, repository cachedRepository, blob, path string, maxBytes int64) ([]byte, error) {
	// The buffer stops Git once the contents pass maxBytes, so an oversized
	// file never enters memory whole.
	result, err := c.watched(signal, repository, repository.url, []string{"cat-file", "blob", blob}, "git cat-file "+path, maxBytes)
	if err != nil {
		return nil, err
	}
	if result.overflowed {
		return nil, newFileTooLarge(path, maxBytes)
	}
	// Reading a blob can download it, so the cache total is enforced after
	// every read as after every fetch.
	if err := c.evict(repository.dir); err != nil {
		return nil, err
	}
	return result.stdout, nil
}

// run runs a Git command on local objects and returns its output. A failure,
// such as a missing Git, a full disk, or a timeout, is a plain error: it says
// nothing about the repository, so no read caches it. maxBuffer 0 is the
// repository limit.
func (c *RepositoryCache) run(signal context.Context, repository gitDirectory, args []string, maxBuffer int64) ([]byte, error) {
	result, err := c.git(signal, repository, args, nil, maxBuffer)
	if err != nil {
		return nil, err
	}
	if result.failed {
		return nil, fmt.Errorf("git %s: %s", args[0], result.diagnostic)
	}
	return result.stdout, nil
}

// limitedBuffer keeps at most max bytes and reports when more arrive.
type limitedBuffer struct {
	mu       sync.Mutex
	buffer   bytes.Buffer
	max      int64
	overflow func()
	over     bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.over {
		return 0, errors.New("maxBuffer exceeded")
	}
	room := b.max - int64(b.buffer.Len())
	if int64(len(p)) > room {
		b.buffer.Write(p[:max(room, 0)])
		b.over = true
		if b.overflow != nil {
			b.overflow()
		}
		return 0, errors.New("maxBuffer exceeded")
	}
	b.buffer.Write(p)
	return len(p), nil
}

func (b *limitedBuffer) result() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buffer.Bytes()...), b.over
}

// commandLine is the escaped command a diagnostic names.
func commandLine(args []string) string {
	parts := make([]string, len(args))
	for i, arg := range args {
		if arg == "" || strings.ContainsAny(arg, " \t\n\"'\\$`") {
			parts[i] = `"` + strings.ReplaceAll(arg, `"`, `\"`) + `"`
		} else {
			parts[i] = arg
		}
	}
	return strings.Join(parts, " ")
}

// git runs Git with options that keep it from running repository-supplied
// programs and allow only the configured transports. Cancellation by signal
// (which carries the lifetime) fails with its cause; stop ends Git with a
// failed result.
func (c *RepositoryCache) git(signal context.Context, repository gitDirectory, args []string, stop context.Context,
	maxBuffer int64) (gitResult, error) {
	if maxBuffer <= 0 {
		maxBuffer = c.options.MaxRepositoryBytes
	}
	env := gitEnv()
	// The allowlist also applies after Git rewrites the URL and to lazy
	// object downloads.
	if repository.policy == policyIndex {
		env["GIT_ALLOW_PROTOCOL"] = "https:ssh"
	}
	settings := []string{
		// An empty `core.askPass` ends Git's askpass lookup where Windows drops
		// the empty `GIT_ASKPASS`, so no dialog opens.
		"core.askPass=", "core.hooksPath=/dev/null", "core.fsmonitor=false", "submodule.recurse=false", "gc.auto=0", "maintenance.auto=false",
		"protocol.allow=never",
	}
	for _, transport := range c.options.Transports {
		settings = append(settings, "protocol."+transport+".allow=always")
	}
	if repository.policy == policyIndex {
		settings = append(settings, "http.followRedirects=false")
	}
	argv := make([]string, 0, 2*len(settings)+len(args))
	for _, setting := range settings {
		argv = append(argv, "-c", setting)
	}
	argv = append(argv, args...)
	command := "git " + commandLine(argv)
	if signal.Err() != nil {
		return gitResult{}, context.Cause(signal)
	}
	cmd := exec.Command("git", argv...)
	cmd.Dir = repository.dir
	cmd.Env = make([]string, 0, len(env))
	for name, value := range env {
		cmd.Env = append(cmd.Env, name+"="+value)
	}
	prepareProcessGroup(cmd)
	var killOnce sync.Once
	kill := func() { killOnce.Do(func() { killProcessGroup(cmd) }) }
	stdout := &limitedBuffer{max: maxBuffer, overflow: kill}
	stderr := &limitedBuffer{max: c.options.MaxRepositoryBytes}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		short := "Command failed with ENOENT: " + command
		if !errors.Is(err, exec.ErrNotFound) && !errors.Is(err, fs.ErrNotExist) {
			short = "Command failed: " + command
		}
		return gitResult{failed: true, diagnostic: short + "\n" + err.Error()}, nil
	}
	timer := time.NewTimer(c.options.Timeout)
	defer timer.Stop()
	var stopDone <-chan struct{}
	if stop != nil {
		stopDone = stop.Done()
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	var waitErr error
	timedOut, cancelled := false, false
	select {
	case waitErr = <-waited:
	case <-timer.C:
		timedOut = true
		kill()
		waitErr = <-waited
	case <-signal.Done():
		cancelled = true
		kill()
		waitErr = <-waited
	case <-stopDone:
		cancelled = true
		kill()
		waitErr = <-waited
	}
	if signal.Err() != nil {
		return gitResult{}, context.Cause(signal)
	}
	out, overflowed := stdout.result()
	errOut, _ := stderr.result()
	failed := waitErr != nil || timedOut || cancelled || overflowed
	short := ""
	switch {
	case timedOut:
		short = fmt.Sprintf("Command timed out after %d milliseconds: %s", c.options.Timeout.Milliseconds(), command)
	case cancelled:
		short = "Command was canceled: " + command
	case overflowed:
		short = fmt.Sprintf("Command's stdout was larger than %d bytes: %s", maxBuffer, command)
	case waitErr != nil:
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) && exitErr.ExitCode() >= 0 {
			short = fmt.Sprintf("Command failed with exit code %d: %s", exitErr.ExitCode(), command)
		} else {
			short = "Command failed: " + command + "\n" + waitErr.Error()
		}
	default:
		short = "Command succeeded: " + command
	}
	return gitResult{
		stdout: out, failed: failed, overflowed: overflowed && int64(len(out)) >= maxBuffer,
		diagnostic: short + "\n" + strings.TrimSpace(string(errOut)),
	}, nil
}

// causeMessage is the message of a request failure without Go's request
// prefix.
func causeMessage(err error) string {
	var urlErr *neturl.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err.Error()
	}
	return err.Error()
}
