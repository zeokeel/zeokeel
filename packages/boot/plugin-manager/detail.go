// Port of DSH packages/boot/plugin-manager/src/bundle-detail.ts and
// index.ts#readBundleDetail / #serveDetailFile.
//
// Detail documents of profile bundles: an installed bundle's `meta.detail`
// file or README from its directory. DSH also reads an official bundle the
// installation offers but has not installed from npm file CDNs; this build
// performs no outbound requests (HANDOFF §0), so an offered bundle's document
// is refused with the client's own detail-failure shape.

package pluginmanager

import (
	"bytes"
	"context"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"

	"github.com/zeokeel/zeokeel/frontend"
	"github.com/zeokeel/zeokeel/packages/api/gateway"
	appboot "github.com/zeokeel/zeokeel/packages/boot/app-boot"
	"github.com/zeokeel/zeokeel/packages/client/connection"
	plugindetail "github.com/zeokeel/zeokeel/packages/util/plugin-detail"
)

// DetailFilePath is DSH `DETAIL_FILE_PATH`: the image route beside a bundle
// detail document.
const DetailFilePath = "/api/plugin-manager/detail-file"

// embeddedPrefix is appboot's form for a package the installation ships.
const embeddedPrefix = "embedded:"

// detailFailure is DSH `remoteFailure`: a detail read failure becomes the
// Remote error clients read.
func detailFailure(err error) error {
	failure, ok := plugindetail.AsDetailFailure(err)
	if !ok {
		return err
	}
	return gateway.NewRemoteError("plugin-manager/detail-unavailable", failure.Message,
		map[string]any{"reason": string(failure.Reason)})
}

// listedBundle is DSH `listedBundle`: one bundle as `listBundles` reports it.
func (m *PluginManager) listedBundle(name string) (BundleInfo, error) {
	bundles, err := m.ListBundles()
	if err != nil {
		return BundleInfo{}, err
	}
	for _, bundle := range bundles {
		if bundle.Name == name {
			return bundle, nil
		}
	}
	return BundleInfo{}, gateway.NewRemoteError("plugin-manager/unknown-bundle",
		"No such bundle: "+name, map[string]any{"name": name})
}

// bundleFiles is DSH `filesOf`: the files of a listed bundle — its directory
// when its files can be read, otherwise its offered npm version (which this
// build does not fetch).
func (m *PluginManager) bundleFiles(bundle BundleInfo) (plugindetail.DetailFiles, error) {
	if bundle.Availability != AvailabilityMissing {
		_, dir, err := appboot.ReadBundleManifest(binName, bundle.Name, m.profile.Dir, m.profile.Options)
		if err != nil {
			return nil, gateway.NewRemoteError("plugin-manager/unknown-bundle", err.Error(),
				map[string]any{"name": bundle.Name})
		}
		if strings.HasPrefix(dir, embeddedPrefix) {
			name := strings.TrimPrefix(dir, embeddedPrefix+"dist/bundles/")
			return newEmbeddedFiles(name, bundle.Version), nil
		}
		return plugindetail.LocalFiles(dir, bundle.Version), nil
	}
	if bundle.InstallTarget == nil || !exactVersion.MatchString(bundle.InstallTarget.Version) {
		return nil, nil
	}
	// DSH reads the offered version from the npm file CDNs. This build makes
	// no outbound requests, so the read fails the way an unreachable CDN does.
	return nil, plugindetail.NewDetailFailure(plugindetail.ReasonNetwork,
		"plugin-manager: this build does not fetch package files from the npm CDNs", nil)
}

// ReadBundleDetail reads a bundle's long description: the Markdown file its
// locale `meta.detail` names in `language`, otherwise its README.
func (m *PluginManager) ReadBundleDetail(
	name, language string, options *ReadBundleDetailOptions,
) (BundleDetail, error) {
	bundle, err := m.listedBundle(name)
	if err != nil {
		return BundleDetail{}, err
	}
	languages, err := plugindetail.LanguageChain(language)
	if err != nil {
		return BundleDetail{}, gateway.NewRemoteError("plugin-manager/invalid-language",
			err.Error(), map[string]any{"language": language})
	}
	// DSH reads the files of a bundle offered at no readable location through
	// `readPackageDocument(...).catch(remoteFailure)`, so a detail failure
	// raised while choosing the files is the same client-visible error the
	// reads raise: `plugin-manager/detail-unavailable` with the reason. Only a
	// non-detail failure (an unresolvable directory) passes through unchanged.
	files, err := m.bundleFiles(bundle)
	if err != nil {
		return BundleDetail{}, detailFailure(err)
	}
	preferred := []string{}
	if options != nil {
		preferred = options.NPMFileSources
	}
	_ = preferred // the CDN preference orders network sources this build never asks
	if files == nil {
		return BundleDetail{Status: "none"}, nil
	}
	document, err := plugindetail.ReadPackageDocument(context.Background(), files, "", languages,
		m.options.DetailMaxBytes)
	if err != nil {
		return BundleDetail{}, detailFailure(err)
	}
	if document == nil {
		return BundleDetail{Status: "none"}, nil
	}
	return BundleDetail{Status: "found", Origin: document.Origin, Path: document.Path,
		Markdown: document.Markdown}, nil
}

// serveDetailFile answers `GET /api/plugin-manager/detail-file?bundle=<name>&
// document=<path>&path=<destination>[&sources=<cdn>,...]` with one image
// beside a bundle document.
func (m *PluginManager) serveDetailFile(request *http.Request) (*connection.Response, error) {
	params := request.URL.Query()
	bundleName, document, imagePath := params.Get("bundle"), params.Get("document"), params.Get("path")
	// Images are read again on every request, so a reinstalled bundle shows its own.
	const cache = "no-store"
	if !params.Has("bundle") || !params.Has("document") || !params.Has("path") {
		return detailImageResponse(nil, plugindetail.ReasonInvalid, cache), nil
	}
	bundle, err := m.listedBundle(bundleName)
	if err != nil {
		if remote := gateway.RemoteErrorOf(err); remote != nil && remote.Code == "plugin-manager/unknown-bundle" {
			return detailImageResponse(nil, "", cache), nil
		}
		return nil, err
	}
	image, err := m.readBundleImage(bundle, document, imagePath)
	if err != nil {
		// DSH's route answers an empty image for both a bundle it cannot list
		// and one whose directory vanished under the listing; a detail failure
		// keeps its reason.
		if remote := gateway.RemoteErrorOf(err); remote != nil && remote.Code == "plugin-manager/unknown-bundle" {
			return detailImageResponse(nil, "", cache), nil
		}
		failure, ok := plugindetail.AsDetailFailure(err)
		if !ok {
			return nil, err
		}
		return detailImageResponse(nil, failure.Reason, cache), nil
	}
	return detailImageResponse(image, "", cache), nil
}

// readBundleImage is DSH `readBundleImage`: the image beside a document, or
// nil for a path outside the bundle, an unsupported type, or a missing file.
func (m *PluginManager) readBundleImage(
	bundle BundleInfo, document, destination string,
) (*plugindetail.DetailImage, error) {
	image := plugindetail.ResolveDetailImage(document, destination)
	if image == nil {
		return nil, nil
	}
	files, err := m.bundleFiles(bundle)
	if err != nil {
		return nil, err
	}
	if files == nil {
		return nil, nil
	}
	content, ok, err := files.Read(context.Background(), image.Path, m.options.DetailImageMaxBytes)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return &plugindetail.DetailImage{Bytes: content, MediaType: image.MediaType}, nil
}

// detailImageResponse converts the shared image response into the Connection
// response shape.
func detailImageResponse(
	image *plugindetail.DetailImage, failure plugindetail.DetailFailureReason, cache string,
) *connection.Response {
	written := plugindetail.DetailImageResponse(image, failure, cache)
	header := http.Header{}
	for name, values := range written.Header {
		header[name] = values
	}
	return &connection.Response{Status: written.Status, Header: header, Body: bytes.NewReader(written.Body)}
}

// embeddedFiles serves one package the installation ships (DSH's
// `localFiles` over the embedded package tree).
type embeddedFiles struct {
	root     fs.FS
	prefix   string
	revision string
}

// embeddedBundleFiles returns the files of an embedded bundle package.
func newEmbeddedFiles(name, revision string) plugindetail.DetailFiles {
	root, err := fs.Sub(frontend.FS, "dist/bundles")
	if err != nil {
		return nil
	}
	return &embeddedFiles{root: root, prefix: name, revision: revision}
}

func (e *embeddedFiles) Key() string {
	return "embedded:" + e.prefix + "@" + e.revision
}

// pathInside rejects an absolute or dotted relative path.
var pathInside = regexp.MustCompile(`^(?:[A-Za-z]:)?/|\x00`)

func (e *embeddedFiles) Read(_ context.Context, name string, maxBytes int64) ([]byte, bool, error) {
	if name == "" || pathInside.MatchString(name) || hasDotSegment(name) {
		return nil, false, nil
	}
	content, err := fs.ReadFile(e.root, path.Join(e.prefix, path.Clean(name)))
	if err != nil {
		return nil, false, nil
	}
	if int64(len(content)) > maxBytes {
		return nil, false, plugindetail.NewDetailFailure(plugindetail.ReasonTooLarge,
			name+" exceeds the byte limit", nil)
	}
	return content, true, nil
}

func (e *embeddedFiles) Readme(ctx context.Context, dir string, maxBytes int64) (*plugindetail.FoundFile, error) {
	entries, err := fs.ReadDir(e.root, path.Join(e.prefix, path.Clean(dir)))
	if err != nil {
		return nil, nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() || entry.Type()&fs.ModeSymlink != 0 {
			names = append(names, entry.Name())
		}
	}
	return plugindetail.ReadmeByName(ctx, e.Read, dir, maxBytes, names)
}

// hasDotSegment reports a `.` or `..` segment, which FileSystem paths never
// carry.
func hasDotSegment(value string) bool {
	for _, segment := range strings.Split(value, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}
