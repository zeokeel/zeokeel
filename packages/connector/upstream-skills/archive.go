// Port of DSH packages/connector/upstream-skills/src/archive.ts.
//
// Download one upstream skill set from a GitHub commit archive: kept files,
// path checks, the size bound, and the digest.

package upstreamskills

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// tarTypeNames are node-tar's entry type names, used in messages.
var tarTypeNames = map[byte]string{
	tar.TypeReg: "File", tar.TypeRegA: "OldFile", tar.TypeLink: "Link", tar.TypeSymlink: "SymbolicLink",
	tar.TypeChar: "CharacterDevice", tar.TypeBlock: "BlockDevice", tar.TypeDir: "Directory", tar.TypeFifo: "FIFO",
	tar.TypeCont: "ContiguousFile", tar.TypeXHeader: "ExtendedHeader", tar.TypeXGlobalHeader: "GlobalExtendedHeader",
	tar.TypeGNULongName: "NextFileHasLongPath", tar.TypeGNULongLink: "NextFileHasLongLinkpath", tar.TypeGNUSparse: "SparseFile",
	'D': "DumpDir", 'M': "ContinuationFile", 'N': "OldGnuLongPath", 'V': "TapeVolumeHeader",
}

// fileTypes are the entry types read as regular files.
var fileTypes = map[byte]bool{tar.TypeReg: true, tar.TypeRegA: true, tar.TypeCont: true}

// Files are kept files keyed by their slash-separated path relative to the
// repository root.
type Files map[string][]byte

// isKept reports whether a path relative to the repository root is one of the
// selection's kept files.
func isKept(selection UpstreamSkillSelection, path string) bool {
	return path == selection.License || (strings.HasPrefix(path, selection.Directory+"/") && !slices.Contains(selection.Exclude, path))
}

var trailingSlash = regexp.MustCompile(`/$`)

// ReadArchive reads the kept files of a gzip commit archive whose entries all
// sit under one top-level directory. It fails when an entry path is empty,
// `.`, `..`, or holds a backslash, entries sit under more than one top-level
// directory, a kept path is not a regular file or appears twice, the kept
// files exceed maxBytes, the license file is missing, or the archive is
// malformed.
func ReadArchive(archive io.Reader, selection UpstreamSkillSelection, maxBytes int64) (Files, error) {
	files := Files{}
	seen := map[string]bool{}
	root := ""
	var bytes int64
	unzipped, err := gzip.NewReader(archive)
	if err != nil {
		return nil, err
	}
	reader := tar.NewReader(unzipped)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		segments := strings.Split(trailingSlash.ReplaceAllString(header.Name, ""), "/")
		for _, segment := range segments {
			if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, `\`) {
				return nil, fmt.Errorf("the archive holds the unsafe path %s", header.Name)
			}
		}
		top, rest := segments[0], segments[1:]
		if root == "" {
			root = top
		}
		if top != root {
			return nil, fmt.Errorf("the archive holds %s outside its top-level directory %s", header.Name, root)
		}
		path := strings.Join(rest, "/")
		if len(rest) == 0 || !isKept(selection, path) || header.Typeflag == tar.TypeDir {
			continue
		}
		if !fileTypes[header.Typeflag] {
			name, ok := tarTypeNames[header.Typeflag]
			if !ok {
				name = string(header.Typeflag)
			}
			return nil, fmt.Errorf("the archive holds %s as a %s, not a regular file", path, name)
		}
		if seen[path] {
			return nil, fmt.Errorf("the archive holds %s twice", path)
		}
		seen[path] = true
		bytes += header.Size
		if bytes > maxBytes {
			return nil, fmt.Errorf("the kept files of the archive exceed %d bytes", maxBytes)
		}
		content, err := io.ReadAll(reader)
		if err != nil {
			return nil, err
		}
		files[path] = content
	}
	if _, ok := files[selection.License]; !ok {
		return nil, fmt.Errorf("the archive holds no %s", selection.License)
	}
	return files, nil
}

// DigestFiles digests files by their sorted paths and their contents: for each
// file `<path>\0<byte length>\0<content>`, as lowercase hexadecimal SHA-256.
func DigestFiles(files Files) string {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	hash := sha256.New()
	for _, path := range paths {
		content := files[path]
		hash.Write([]byte(path + "\x00" + strconv.Itoa(len(content)) + "\x00"))
		hash.Write(content)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// WriteFiles writes files under an existing directory at their repository
// paths.
func WriteFiles(files Files, into string) error {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		file := filepath.Join(append([]string{into}, strings.Split(path, "/")...)...)
		if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil {
			return err
		}
		if err := os.WriteFile(file, files[path], 0o666); err != nil {
			return err
		}
	}
	return nil
}

var trailingSlashes = regexp.MustCompile(`/+$`)

// ArchiveURL is the archive URL of a selection's commit under one download
// prefix: `<prefix>/<owner>/<repository>/tar.gz/<commit>`.
func ArchiveURL(base string, selection UpstreamSkillSelection) string {
	return trailingSlashes.ReplaceAllString(base, "") + "/" + selection.Repository + "/tar.gz/" + selection.Commit
}

// get performs the archive GET.
func get(ctx context.Context, url string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(request)
}

// fetchHook replaces get in tests (they redirect the HTTPS prefix).
var fetchHook atomic.Pointer[func(ctx context.Context, url string) (*http.Response, error)]

func fetch(ctx context.Context, url string) (*http.Response, error) {
	if hook := fetchHook.Load(); hook != nil {
		return (*hook)(ctx, url)
	}
	return get(ctx, url)
}

// FetchArchive downloads an archive and reads its kept files.
func FetchArchive(ctx context.Context, url string, selection UpstreamSkillSelection, maxBytes int64) (Files, error) {
	response, err := fetch(ctx, url)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return nil, fmt.Errorf("%s returned HTTP %d", url, response.StatusCode)
	}
	return ReadArchive(response.Body, selection, maxBytes)
}

// DownloadSkillSet downloads the archive of the pinned commit from the first
// prefix whose kept files match the pinned size and digest. Each prefix may
// take timeoutMs to deliver the whole archive. Cancelling signal stops
// without trying the next prefix and returns its cause; warn receives one
// message and error for each prefix that fails.
func DownloadSkillSet(signal context.Context, set UpstreamSkillSet, urls []string, timeoutMs int64, warn func(message string, err error)) (Files, error) {
	var failure error
	for _, base := range urls {
		url := ArchiveURL(base, set.UpstreamSkillSelection)
		files, err := func() (Files, error) {
			attempt, cancel := context.WithTimeout(signal, time.Duration(timeoutMs)*time.Millisecond)
			defer cancel()
			files, err := FetchArchive(attempt, url, set.UpstreamSkillSelection, set.Bytes)
			if err != nil {
				return nil, err
			}
			if DigestFiles(files) != set.Sha256 {
				return nil, fmt.Errorf("the kept files of %s do not match the pinned digest", url)
			}
			return files, nil
		}()
		if err == nil {
			return files, nil
		}
		if signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		failure = err
		warn(fmt.Sprintf("downloading the upstream skills from %s failed", base), err)
	}
	return nil, fmt.Errorf("could not download the upstream skills of %s at %s from any skills URL: %w", set.Repository, set.Commit, failure)
}
