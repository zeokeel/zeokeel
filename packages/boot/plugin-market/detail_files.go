// Port of DSH packages/boot/plugin-market/src/detail-files.ts.
//
// Git repository files for plugin detail documents, through GitHub or GitLab
// single-file APIs with a cached partial clone as the fallback for
// repositories those APIs cannot serve anonymously.

package pluginmarket

import (
	"context"
	"fmt"
	"slices"

	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
	pmi "github.com/zeokeel/zeokeel/packages/util/plugin-market-index"
)

// RepositoryRef is a repository as single-file APIs and Git address it.
type RepositoryRef struct {
	// Host is the lower-case host name, without port.
	Host string
	// Project is the project path below the host, such as `owner/repo` or
	// `group/subgroup/project`, without `.git`.
	Project string
	// URL is the URL Git fetches from: `https://<host>/<project>.git`, or the
	// configured http(s) URL as written for other forms.
	URL string
}

// RepositoryReader is the clone cache's reads (DSH
// `Pick<RepositoryCache, 'isPublic' | 'read' | 'readme'>`). commit "" is the
// default branch.
type RepositoryReader interface {
	IsPublic(url string) (bool, error)
	Read(ctx context.Context, url, commit, path string, maxBytes int64) ([]byte, bool, error)
	Readme(ctx context.Context, url, commit, dir string, maxBytes int64) (*plugindetail.FoundFile, error)
}

// RepositoryFileOptions are the single-file API settings and the clone
// fallback of repository sources.
type RepositoryFileOptions struct {
	plugindetail.RemoteFileOptions
	// GitlabHosts are the lower-case hosts serving the GitLab repository
	// files API; `github.com` always uses GitHub's raw file host.
	GitlabHosts []string
	// Cache is the clone cache's reads.
	Cache RepositoryReader
}

func apiURL(api string, repository RepositoryRef, ref, path string) string {
	if api == "github" {
		return "https://raw.githubusercontent.com/" + repository.Project + "/" + plugindetail.EncodeURIComponent(ref) + "/" +
			plugindetail.EncodePath(path)
	}
	// The repository URL's origin keeps a self-hosted GitLab's scheme and port.
	origin := ""
	if parsed, ok := pmi.ParseWHATWGURL(repository.URL); ok {
		origin = parsed.Origin()
	}
	return origin + "/api/v4/projects/" + plugindetail.EncodeURIComponent(repository.Project) + "/repository/files/" +
		plugindetail.EncodeURIComponent(path) + "/raw?ref=" + plugindetail.EncodeURIComponent(ref)
}

// repositoryFiles are the files of one repository at a commit, or at its
// default branch.
type repositoryFiles struct {
	repository RepositoryRef
	commit     string
	ref        string
	api        string
	options    RepositoryFileOptions
}

// RepositoryFiles is the files of one repository at a commit ("" for the
// default branch). Hosts with a single-file API are read through it; a
// missing answer is confirmed with an anonymous request to the repository's
// smart HTTP endpoint, and a repository that needs credentials, or a host
// without such an API, is read from the cached partial clone.
func RepositoryFiles(repository RepositoryRef, commit string, options RepositoryFileOptions) plugindetail.DetailFiles {
	api := ""
	if repository.Host == "github.com" {
		api = "github"
	} else if slices.Contains(options.GitlabHosts, repository.Host) {
		api = "gitlab"
	}
	ref := commit
	if ref == "" {
		ref = "HEAD"
	}
	return &repositoryFiles{repository: repository, commit: commit, ref: ref, api: api, options: options}
}

func (f *repositoryFiles) Key() string { return "git:" + f.repository.URL + "#" + f.ref }

// fromAPI is an API read: the bytes, or ok=false for an answer that does not
// distinguish a missing file from a private repository.
func (f *repositoryFiles) fromAPI(ctx context.Context, path string, maxBytes int64) ([]byte, bool, error) {
	body, err := plugindetail.FetchBody(ctx, apiURL(f.api, f.repository, f.ref, path), maxBytes, f.options.RemoteFileOptions)
	if err != nil {
		return nil, false, err
	}
	if body.OK {
		return body.Bytes, true, nil
	}
	if body.Status != 404 && body.Status != 401 && body.Status != 403 {
		return nil, false, plugindetail.NewDetailFailure(plugindetail.ReasonNetwork,
			fmt.Sprintf("%s: %s answered HTTP %d", f.repository.URL, path, body.Status), nil)
	}
	return nil, false, nil
}

func (f *repositoryFiles) Read(ctx context.Context, path string, maxBytes int64) ([]byte, bool, error) {
	if f.api != "" {
		bytes, ok, err := f.fromAPI(ctx, path, maxBytes)
		if err != nil {
			return nil, false, err
		}
		if ok {
			return bytes, true, nil
		}
		public, err := f.options.Cache.IsPublic(f.repository.URL)
		if err != nil {
			return nil, false, err
		}
		if public {
			return nil, false, nil
		}
	}
	return f.options.Cache.Read(ctx, f.repository.URL, f.commit, path, maxBytes)
}

func (f *repositoryFiles) Readme(ctx context.Context, dir string, maxBytes int64) (*plugindetail.FoundFile, error) {
	if f.api != "" {
		// The first name settles most lookups; the others are worth asking
		// only where a miss is authoritative.
		found, err := plugindetail.ReadmeByName(ctx, f.fromAPI, dir, maxBytes, plugindetail.ReadmeNames[:1])
		if err != nil || found != nil {
			return found, err
		}
		public, err := f.options.Cache.IsPublic(f.repository.URL)
		if err != nil {
			return nil, err
		}
		if public {
			return plugindetail.ReadmeByName(ctx, f.fromAPI, dir, maxBytes, plugindetail.ReadmeNames[1:])
		}
	}
	return f.options.Cache.Readme(ctx, f.repository.URL, f.commit, dir, maxBytes)
}
