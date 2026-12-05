// Port of DSH packages/experimental/deepseek-chat-import/tests/helpers/zip.ts.
//
// ZIP fixtures shared by the importer tests. zipSync emulates fflate's
// `zipSync`: entries in insertion order, sizes in the local header, no extra
// fields, no data descriptors, deflate at level 6 unless a level is given.

package deepseekchatimport

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"hash/crc32"
	"strings"
	"testing"
)

// zipEntry is one fflate `Zippable` member; level -1 is fflate's default (6).
type zipEntry struct {
	name  string
	data  []byte
	level int
}

func entry(name string, data []byte) zipEntry { return zipEntry{name: name, data: data, level: -1} }

func textEntry(name, text string) zipEntry { return entry(name, []byte(text)) }

func leveled(name string, data []byte, level int) zipEntry {
	return zipEntry{name: name, data: data, level: level}
}

func zipSync(t testing.TB, entries ...zipEntry) []byte {
	t.Helper()
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, item := range entries {
		header := &zip.FileHeader{Name: item.name, Method: zip.Deflate, CRC32: crc32.ChecksumIEEE(item.data), UncompressedSize64: uint64(len(item.data))}
		payload := item.data
		if item.level == 0 {
			header.Method = zip.Store
		} else {
			level := item.level
			if level < 0 {
				level = 6
			}
			var compressed bytes.Buffer
			deflater, err := flate.NewWriter(&compressed, level)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := deflater.Write(item.data); err != nil {
				t.Fatal(err)
			}
			if err := deflater.Close(); err != nil {
				t.Fatal(err)
			}
			payload = compressed.Bytes()
		}
		header.CompressedSize64 = uint64(len(payload))
		target, err := writer.CreateRaw(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := target.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// damagedZip is a ZIP whose deflated entry name has its compressed data
// overwritten.
func damagedZip(t testing.TB, entries []zipEntry, name string) []byte {
	t.Helper()
	// A spread key that already exists keeps its object-literal position.
	damaged := leveled(name, []byte(strings.Repeat("compressible ", 64)), 9)
	merged := append([]zipEntry{}, entries...)
	if index := entryIndex(merged, name); index >= 0 {
		merged[index] = damaged
	} else {
		merged = append(merged, damaged)
	}
	archive := zipSync(t, merged...)
	// The first occurrence of the name ends its local header; deflate data follows (no extra field).
	start := bytes.Index(archive, []byte(name)) + len(name)
	for index := start; index < start+4; index++ {
		archive[index] = 0xff
	}
	return archive
}

func entryIndex(entries []zipEntry, name string) int {
	for index, item := range entries {
		if item.name == name {
			return index
		}
	}
	return -1
}

// duplicateNameZip is a ZIP that lists two entries under one name: every
// occurrence of alias in the local and central headers is rewritten to the
// equally long duplicate.
func duplicateNameZip(t testing.TB, entries []zipEntry, duplicate, alias string) []byte {
	t.Helper()
	if len(duplicate) != len(alias) {
		t.Fatal("the duplicate and alias names must have the same length")
	}
	return bytes.ReplaceAll(zipSync(t, entries...), []byte(alias), []byte(duplicate))
}

// misdeclaredZip is a ZIP whose central directory declares `declared`
// uncompressed bytes for entry name regardless of its real size.
func misdeclaredZip(t testing.TB, entries []zipEntry, name string, declared uint32) []byte {
	t.Helper()
	archive := zipSync(t, entries...)
	encoded := []byte(name)
	// The second occurrence of the name follows its 46-byte central directory header; the size field sits at offset 24.
	first := bytes.Index(archive, encoded)
	central := first + len(encoded) + bytes.Index(archive[first+len(encoded):], encoded) - 46
	binary.LittleEndian.PutUint32(archive[central+24:], declared)
	return archive
}

// localNameZip is a ZIP whose local header names name as the equally long
// alias, leaving the central directory under the real name.
func localNameZip(t testing.TB, entries []zipEntry, name, alias string) []byte {
	t.Helper()
	if len(name) != len(alias) {
		t.Fatal("the local name and its alias must have the same length")
	}
	archive := zipSync(t, entries...)
	// The first occurrence is the local file header; the directory keeps the real name.
	copy(archive[bytes.Index(archive, []byte(name)):], alias)
	return archive
}

// localCompressedSizeZip is a ZIP whose local header claims entry name
// carries far more compressed bytes than the archive holds.
func localCompressedSizeZip(t testing.TB, entries []zipEntry, name string) []byte {
	t.Helper()
	archive := zipSync(t, entries...)
	// The local header is 30 bytes; its compressed size sits at offset 18.
	binary.LittleEndian.PutUint32(archive[bytes.Index(archive, []byte(name))-30+18:], 0x7fffffff)
	return archive
}
