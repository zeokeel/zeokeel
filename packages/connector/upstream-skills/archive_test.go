// Port of DSH packages/connector/upstream-skills/tests/archive.spec.ts.

package upstreamskills

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

func read(t *testing.T, archive []byte, maxBytes int64) (map[string]string, error) {
	t.Helper()
	files, err := ReadArchive(bytes.NewReader(archive), selection, maxBytes)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for p, c := range files {
		out[p] = string(c)
	}
	return out, nil
}

func withLicense(t *testing.T, entries ...archiveEntry) []byte {
	return tarball(t, append([]archiveEntry{{path: root + "/LICENSE", content: "MIT\n"}}, entries...))
}

func mustFail(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v, want %q", err, want)
	}
}

func TestReadArchiveKeepsTheDirectoryAndTheLicense(t *testing.T) {
	got, err := read(t, repository(t, kept), 1_000_000)
	if err != nil || !reflect.DeepEqual(got, kept) {
		t.Fatal(got, err)
	}
	files, err := ReadArchive(iotest.OneByteReader(bytes.NewReader(repository(t, kept))), selection, 1_000_000)
	if err != nil || len(files) != len(kept) {
		t.Fatal(files, err)
	}
}

func TestReadArchiveRefusesUnsafePaths(t *testing.T) {
	for _, path := range []string{
		root + "/skills/../../etc/passwd", root + "/skills/./alpha/SKILL.md", root + "//skills/alpha/SKILL.md",
		"/etc/passwd", root + `/skills/alpha\SKILL.md`,
	} {
		after := archiveEntry{path: root + "/skills/alpha/../../after", content: "x"}
		_, err := read(t, withLicense(t, archiveEntry{path: path, content: "x"}, after), 1_000_000)
		mustFail(t, err, "the archive holds the unsafe path "+path)
	}
}

func TestReadArchiveRefusesEntriesOutsideTheTopLevelDirectory(t *testing.T) {
	_, err := read(t, withLicense(t, archiveEntry{path: "other/skills/alpha/SKILL.md", content: "x"}), 1_000_000)
	mustFail(t, err, "the archive holds other/skills/alpha/SKILL.md outside its top-level directory "+root)
}

func TestReadArchiveRefusesKeptLinks(t *testing.T) {
	_, err := read(t, withLicense(t, archiveEntry{path: root + "/skills/alpha/SKILL.md", typeflag: tar.TypeSymlink, linkpath: "/etc/passwd"}), 1_000_000)
	mustFail(t, err, "the archive holds skills/alpha/SKILL.md as a SymbolicLink, not a regular file")
	_, err = read(t, withLicense(t, archiveEntry{path: root + "/skills/alpha/data", typeflag: tar.TypeLink, linkpath: root + "/LICENSE"}), 1_000_000)
	mustFail(t, err, "the archive holds skills/alpha/data as a Link, not a regular file")
	got, err := read(t, withLicense(t, archiveEntry{path: root + "/docs/link", typeflag: tar.TypeSymlink, linkpath: "/etc/passwd"}), 1_000_000)
	if err != nil || !reflect.DeepEqual(got, map[string]string{"LICENSE": "MIT\n"}) {
		t.Fatal(got, err)
	}
}

func TestReadArchiveRefusesDuplicatesSizeAndMissingLicense(t *testing.T) {
	_, err := read(t, withLicense(t, archiveEntry{path: root + "/LICENSE", content: "other\n"}), 1_000_000)
	mustFail(t, err, "the archive holds LICENSE twice")
	var total int64
	for _, c := range kept {
		total += int64(len(c))
	}
	if _, err := read(t, repository(t, kept), total); err != nil {
		t.Fatal(err)
	}
	_, err = read(t, repository(t, kept), total-1)
	mustFail(t, err, "the kept files of the archive exceed "+itoa(total-1)+" bytes")
	_, err = read(t, withLicense(t, archiveEntry{path: root + "/skills/big.md", content: strings.Repeat("x", 4096)}), 100)
	mustFail(t, err, "the kept files of the archive exceed 100 bytes")
	_, err = read(t, tarball(t, []archiveEntry{{path: root + "/skills/alpha/SKILL.md", content: "x"}}), 1_000_000)
	mustFail(t, err, "the archive holds no LICENSE")
	if _, err := read(t, []byte(strings.Repeat("not an archive, only text that is long enough to fill a header block", 10)), 1_000_000); err == nil {
		t.Fatal("text accepted")
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestDigestFiles(t *testing.T) {
	files := Files{"skills/b.md": []byte("é"), "LICENSE": []byte("x")}
	h := sha256.New()
	h.Write([]byte("LICENSE\x001\x00x"))
	h.Write([]byte("skills/b.md\x002\x00é"))
	if got := DigestFiles(files); got != hex.EncodeToString(h.Sum(nil)) {
		t.Fatal(got)
	}
	digest := DigestFiles(Files{"LICENSE": []byte("x")})
	if DigestFiles(Files{"LICENSE.md": []byte("x")}) == digest || DigestFiles(Files{"LICENSE": []byte("y")}) == digest {
		t.Fatal("digest ignores path or content")
	}
}
