// Port of DSH packages/connector/dingtalk/src/release.ts.
//
// The pinned dws release the plugin installs into the DSH cache: the
// executable and the upstream skills. In a profile they go to that profile's
// own cache directory, where the release in place replaces the earlier ones.

package dingtalk

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/internal/nodeos"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
)

// PROGRAM is the name dws's guides and scripts run it by.
const PROGRAM = "dws"

var (
	// skillFiles are the `dws-skills.zip` entries the upstream skills
	// directory keeps: the multi-mode skills and the root license files.
	skillFiles = regexp.MustCompile(`^(?:multi/.+|LICENSE|NOTICE)$`)
	// published names the cache entries a release publishes:
	// `dws-<version>-<platform>-<arch>`, `dws-skills-<version>`, and `skill-<digest>`.
	published = regexp.MustCompile(`^(?:dws|skill)-`)
)

// ExecutableFileName names the executable file as the release archives
// carry it: `dws`, or `dws.exe` on Windows (platform is a Node
// `process.platform` value).
func ExecutableFileName(platform string) string {
	if platform == "win32" {
		return PROGRAM + ".exe"
	}
	return PROGRAM
}

// file is the executable's file name on this Host.
var file = ExecutableFileName(nodeos.Platform())

func notExecutable(binDir string) error {
	return fmt.Errorf("dingtalk: %s is not executable; set binDir to a directory containing an executable %s", filepath.Join(binDir, file), file)
}

func notSkillsDir(skillsDir string) error {
	return fmt.Errorf("dingtalk: skillsDir %s is not a directory; set it to the extracted multi directory of dws-skills.zip", skillsDir)
}

// DwsArchive is one release asset as the release's `checksums.txt` and asset
// list describe it.
type DwsArchive struct {
	// Name is the asset name under the release tag.
	Name string
	// Bytes is the exact size; a response declaring another
	// `Content-Length` is refused before its body is read.
	Bytes int64
	// Sha256 is the lowercase hexadecimal SHA-256 digest.
	Sha256 string
}

// DwsReleaseManifest is one dws release: its executable archives keyed by
// `<platform>-<arch>`, and its platform-independent skills archive
// (`dws-skills.zip`, whose `multi/` directory holds one directory per
// upstream skill).
type DwsReleaseManifest struct {
	Version  string
	Archives map[string]DwsArchive
	Skills   DwsArchive
}

// DWS_RELEASE is the release this plugin version installs.
var DWS_RELEASE = DwsReleaseManifest{
	Version: "1.0.64",
	Archives: map[string]DwsArchive{
		"darwin-arm64": {Name: "dws-darwin-arm64.tar.gz", Bytes: 16_333_159, Sha256: "6a33ac7573343ba1cfb26ef126cfa1bdd17e126ddfdff49e450bae336107da23"},
		"darwin-x64":   {Name: "dws-darwin-amd64.tar.gz", Bytes: 17_987_992, Sha256: "c3c7cde614012ef217debaeb80b42857b0f49e2227bfd8d88718c7aff8718e26"},
		"linux-arm64":  {Name: "dws-linux-arm64.tar.gz", Bytes: 17_654_096, Sha256: "351504a475b60c51a7b4abeb1a79f4e8de8b2ce1f06f97e0a5791a996bfe29a9"},
		"linux-x64":    {Name: "dws-linux-amd64.tar.gz", Bytes: 18_807_746, Sha256: "68fd68effdb05c4f7af5771dfc7bf6c10d97d219b3fb992dc99165b198fddb32"},
		"win32-x64":    {Name: "dws-windows-amd64.zip", Bytes: 20_453_705, Sha256: "c037bd1a66d50d8427b446ae479e60b8548600f0b5296c0d90d97c8ab898bdd6"},
	},
	Skills: DwsArchive{Name: "dws-skills.zip", Bytes: 3_260_967, Sha256: "106999fc60c713aabbcf67fc183553d62feae210bf650a148ed38670468389de"},
}

// DwsProfile is the profile that loads the plugin: its Harness home and its name.
type DwsProfile struct {
	Home string
	Name string
}

// DwsReleaseOptions are where dws and its skills come from.
type DwsReleaseOptions struct {
	// BinDir is an absolute directory holding an executable `dws`, `dws.exe`
	// on Windows; when set, the executable is not downloaded.
	BinDir string
	// SkillsDir holds the upstream skills laid out as `multi/` in
	// `dws-skills.zip`; when set, they are not downloaded.
	SkillsDir string
	// ReleaseURLs are download prefixes tried in order; each serves
	// `v<version>/<asset name>`.
	ReleaseURLs []string
	// ReleaseTimeoutMs is how long one prefix may take to deliver an asset
	// before the next one is tried.
	ReleaseTimeoutMs float64
	// Profile's downloads go to its own cache directory,
	// `$DSH_HOME/cache/dingtalk/<profile>`. Without one they go to
	// `$DSH_HOME/cache/dingtalk`, which several installations may share.
	Profile *DwsProfile
}

// platformKey is `<process.platform>-<process.arch>` (a test seam).
var platformKey = func() string { return nodeos.Platform() + "-" + nodeos.Arch() }

// httpClient fetches the release assets (DSH global fetch; a test seam).
var httpClient = http.DefaultClient

// DwsRelease locates dws and the `dingtalk` skill, and installs from the
// pinned release whichever is missing.
type DwsRelease struct {
	// Directory holds `dws` (`dws.exe` on Windows): `binDir`, or
	// `dws-<version>-<platform>-<arch>` in the cache directory.
	Directory string
	// SkillRoot is `skill-<digest>` in the cache directory: a copy of the
	// packaged `dingtalk/SKILL.md` and a `dingtalk/guides` link to the
	// upstream skills. The digest covers the entry and the link target, so a
	// published root never changes.
	SkillRoot string

	options DwsReleaseOptions
	logger  *cordis.Logger
	release DwsReleaseManifest
	// guides is where the guides link points: `skillsDir`, or
	// `dws-skills-<version>` in the cache directory.
	guides string
	// owned is the profile's own cache directory, whose other releases Prune
	// deletes; "" without a profile.
	owned   string
	entry   []byte
	archive *DwsArchive

	mu     sync.Mutex
	pruned bool
}

// NewDwsRelease publishes the skill root at once when the upstream skills are
// already present, so the first skill catalog lists it. release nil is
// DWS_RELEASE. It fails when `binDir` holds no executable `dws`, `skillsDir`
// is not a directory, the release has no archive for this platform, or the
// skill root cannot be written.
func NewDwsRelease(options DwsReleaseOptions, logger *cordis.Logger, release *DwsReleaseManifest) (*DwsRelease, error) {
	if release == nil {
		release = &DWS_RELEASE
	}
	r := &DwsRelease{options: options, logger: logger, release: *release}
	cache := homepaths.DshCachePath("dingtalk")
	if options.Profile != nil {
		// Only the processes of the profile read its cache directory.
		r.owned = homepaths.DshCachePathIn(options.Profile.Home, "dingtalk", options.Profile.Name)
		cache = r.owned
	}
	if options.BinDir == "" {
		platform := platformKey()
		archive, ok := release.Archives[platform]
		if !ok {
			return nil, fmt.Errorf("dingtalk: dws %s has no release archive for %s; set binDir", release.Version, platform)
		}
		r.archive = &archive
		r.Directory = filepath.Join(cache, fmt.Sprintf("dws-%s-%s", release.Version, platform))
	} else {
		r.Directory = options.BinDir
		if !r.executable() {
			return nil, notExecutable(options.BinDir)
		}
	}
	if options.SkillsDir == "" {
		r.guides = filepath.Join(cache, "dws-skills-"+release.Version)
	} else {
		guides, err := filepath.Abs(options.SkillsDir)
		if err != nil {
			return nil, err
		}
		r.guides = guides
		if info, err := os.Stat(r.guides); err != nil || !info.IsDir() {
			return nil, notSkillsDir(options.SkillsDir)
		}
	}
	entry, err := packagedSkills.ReadFile("skills/dingtalk/SKILL.md")
	if err != nil {
		return nil, err
	}
	r.entry = entry
	digest := sha256.New()
	digest.Write(r.entry)
	digest.Write([]byte{0})
	digest.Write([]byte(r.guides))
	r.SkillRoot = filepath.Join(cache, "skill-"+hex.EncodeToString(digest.Sum(nil))[:16])
	if exists(r.guides) {
		if err := r.assemble(); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Installed reports whether Directory holds an executable `dws`, the
// upstream skills exist, and the skill root is published.
func (r *DwsRelease) Installed() bool {
	return r.executable() && exists(r.guides) && r.published()
}

// Install downloads whichever of the executable archive and the skills
// archive is missing, verifies its size and digest, extracts it beside its
// cache directory, and publishes it there by rename; then publishes the skill
// root. A prefix that does not deliver an asset within `releaseTimeoutMs` is
// skipped for the next one. A directory that another process published first
// is kept. A failure other than an abort is logged as a warning before it is
// returned, because the account operation that runs the installation discards
// it. A finished installation starts Prune without waiting for it.
func (r *DwsRelease) Install(signal context.Context) error {
	if err := r.prepare(signal); err != nil {
		if signal.Err() == nil {
			r.warn("dingtalk: could not install dws and its skills", err)
		}
		return err
	}
	go r.Prune()
	return nil
}

// Prune deletes from the profile's own cache directory every published dws,
// skills directory, and skill root that this release does not use, once: on
// the first call that finds Installed true. It deletes nothing without a
// profile or while Installed is false. An entry that cannot be deleted is
// logged as a warning and stays until a later load. It never fails.
func (r *DwsRelease) Prune() {
	r.mu.Lock()
	if r.owned == "" || r.pruned || !r.Installed() {
		r.mu.Unlock()
		return
	}
	r.pruned = true
	r.mu.Unlock()
	directory, _ := filepath.Abs(r.Directory)
	used := map[string]bool{directory: true, r.guides: true, r.SkillRoot: true}
	entries, err := os.ReadDir(r.owned)
	if err == nil {
		for _, entry := range entries {
			p := filepath.Join(r.owned, entry.Name())
			if published.MatchString(entry.Name()) && !used[p] {
				if err = removeAll(p); err != nil {
					break
				}
			}
		}
	}
	if err != nil {
		r.warn("dingtalk: could not delete the dws files this release replaces", err)
	}
}

// removeAll is `rm -rf` (a test seam).
var removeAll = os.RemoveAll

func (r *DwsRelease) warn(message string, err error) {
	if r.logger != nil {
		r.logger.Warn(message, map[string]any{"error": err.Error()})
	}
}

func (r *DwsRelease) prepare(signal context.Context) error {
	if !r.executable() {
		archive := r.archive
		if archive == nil {
			return notExecutable(r.Directory)
		}
		data, err := r.download(*archive, signal)
		if err != nil {
			return err
		}
		err = r.publish(r.Directory, r.executable, signal, func(staging, into string) error {
			if strings.HasSuffix(archive.Name, ".zip") {
				return unpackExecutable(data, into)
			}
			return extractTarGz(data, into)
		})
		if err != nil {
			return err
		}
		if !r.executable() {
			return fmt.Errorf("dingtalk: %s holds no executable %s", archive.Name, file)
		}
	}
	if !exists(r.guides) {
		if r.options.SkillsDir != "" {
			return notSkillsDir(r.options.SkillsDir)
		}
		data, err := r.download(r.release.Skills, signal)
		if err != nil {
			return err
		}
		if err := r.publish(r.guides, func() bool { return exists(r.guides) }, signal, func(_, into string) error { return unpackSkills(data, into) }); err != nil {
			return err
		}
	}
	return r.assemble()
}

func (r *DwsRelease) executable() bool {
	return nodeos.AccessExecutable(filepath.Join(r.Directory, file)) == nil
}

func (r *DwsRelease) published() bool {
	return exists(filepath.Join(r.SkillRoot, "dingtalk", "SKILL.md"))
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// rename is the publishing rename (a test seam).
var rename = os.Rename

// publish fills a sibling staging directory, then renames its output to
// directory unless another process published one first.
func (r *DwsRelease) publish(directory string, present func() bool, signal context.Context, fill func(staging, into string) error) error {
	staging := filepath.Join(filepath.Dir(directory), "."+filepath.Base(directory)+"-"+randomUUID())
	into := filepath.Join(staging, "out")
	if err := os.MkdirAll(into, 0o755); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := fill(staging, into); err != nil {
		return err
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	if !present() {
		if err := os.RemoveAll(directory); err != nil {
			return err
		}
		if err := rename(into, directory); err != nil && !present() {
			return err
		}
	}
	return nil
}

// assemble publishes the skill root the same way, synchronously, so a
// constructor-time root is in place before the first catalog.
func (r *DwsRelease) assemble() error {
	if r.published() {
		return nil
	}
	staging := filepath.Join(filepath.Dir(r.SkillRoot), "."+filepath.Base(r.SkillRoot)+"-"+randomUUID())
	skill := filepath.Join(staging, "dingtalk")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), r.entry, 0o644); err != nil {
		return err
	}
	// Windows creates a junction, which needs no symlink privilege.
	if err := linkDirectory(r.guides, filepath.Join(skill, "guides")); err != nil {
		return err
	}
	if err := os.RemoveAll(r.SkillRoot); err != nil {
		return err
	}
	if err := rename(staging, r.SkillRoot); err != nil && !r.published() {
		return err
	}
	return nil
}

func (r *DwsRelease) download(archive DwsArchive, signal context.Context) ([]byte, error) {
	var failure error
	for _, base := range r.options.ReleaseURLs {
		address := strings.TrimRight(base, "/") + "/v" + r.release.Version + "/" + archive.Name
		limited, cancel := context.WithTimeout(signal, time.Duration(r.options.ReleaseTimeoutMs*float64(time.Millisecond)))
		data, err := r.fetchArchive(limited, address, archive)
		cancel()
		if err == nil {
			return data, nil
		}
		if signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		failure = err
		origin := address
		if parsed, perr := url.Parse(address); perr == nil {
			origin = parsed.Scheme + "://" + parsed.Host
		}
		r.warn(fmt.Sprintf("dingtalk: downloading %s from %s failed", archive.Name, origin), err)
	}
	return nil, fmt.Errorf("dingtalk: could not download %s of dws %s from any release URL: %w", archive.Name, r.release.Version, failure)
}

func (r *DwsRelease) fetchArchive(signal context.Context, address string, archive DwsArchive) ([]byte, error) {
	request, err := http.NewRequestWithContext(signal, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	// The declared length is compared with the pinned size, so the body must not be re-encoded.
	request.Header.Set("Accept-Encoding", "identity")
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	// The declared length bounds the body read into memory.
	if response.StatusCode < 200 || response.StatusCode > 299 || response.ContentLength != archive.Bytes {
		length := response.Header.Get("Content-Length")
		if length == "" {
			length = "no"
		}
		return nil, fmt.Errorf("%s returned HTTP %d with %s content length", address, response.StatusCode, length)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, archive.Bytes))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != archive.Sha256 {
		return nil, fmt.Errorf("%s does not match the pinned %s of dws %s", address, archive.Name, r.release.Version)
	}
	return data, nil
}

// unpackExecutable writes the executable at the root of a zip release
// archive, the Windows form, into into.
func unpackExecutable(data []byte, into string) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, entry := range reader.File {
		if entry.Name != file {
			continue
		}
		content, err := readZipEntry(entry)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(into, file), content, 0o755)
	}
	return nil
}

func readZipEntry(entry *zip.File) ([]byte, error) {
	rc, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(rc)
}

// unpackSkills writes the multi-mode skills of `dws-skills.zip` and its root
// `LICENSE` and `NOTICE` into into.
func unpackSkills(data []byte, into string) error {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, entry := range reader.File {
		name := entry.Name
		if !skillFiles.MatchString(name) || strings.HasSuffix(name, "/") {
			continue
		}
		segments := strings.Split(strings.TrimPrefix(name, "multi/"), "/")
		for _, segment := range segments {
			if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, `\`) {
				return fmt.Errorf("dingtalk: dws-skills.zip holds the unsafe path %s", name)
			}
		}
		content, err := readZipEntry(entry)
		if err != nil {
			return err
		}
		target := filepath.Join(append([]string{into}, segments...)...)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, content, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// extractTarGz extracts a gzip tarball's directories and regular files into
// into, keeping their modes (node-tar `x({ file, cwd })`); entries whose path
// leaves into are skipped, as node-tar strips them.
func extractTarGz(data []byte, into string) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(strings.TrimLeft(header.Name, "/"))
		if name == "." || name == ".." || strings.HasPrefix(name, "../") {
			continue
		}
		target := filepath.Join(into, filepath.FromSlash(name))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, os.FileMode(header.Mode&0o777))
			if err != nil {
				return err
			}
			_, err = io.Copy(out, reader)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
	}
}
