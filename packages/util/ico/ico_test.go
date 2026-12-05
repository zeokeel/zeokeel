package ico

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// The resource object must be a COFF object the Go linker accepts: a `.rsrc`
// section whose contents are the icon directory the loader reads.
func TestWriteSysoCarriesTheIconDirectory(t *testing.T) {
	iconPath := filepath.Join("..", "..", "..", "build", "icons", "zeokeel.ico")
	if _, err := os.Stat(iconPath); err != nil {
		t.Skipf("icon not rendered yet (make icons): %v", err)
	}
	out := filepath.Join(t.TempDir(), "windows_amd64.syso")
	if err := WriteSyso(iconPath, out, "amd64"); err != nil {
		t.Fatalf("WriteSyso: %v", err)
	}
	object, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if machine := binary.LittleEndian.Uint16(object[0:]); machine != 0x8664 {
		t.Fatalf("machine = %#x, want 0x8664", machine)
	}
	if sections := binary.LittleEndian.Uint16(object[2:]); sections != 1 {
		t.Fatalf("sections = %d, want 1", sections)
	}
	if name := string(bytes.TrimRight(object[20:28], "\x00")); name != ".rsrc" {
		t.Fatalf("section name = %q, want .rsrc", name)
	}
	size := binary.LittleEndian.Uint32(object[20+16:])
	pointer := binary.LittleEndian.Uint32(object[20+20:])
	section := object[pointer : pointer+size]

	// Root directory: two types, RT_ICON (3) and RT_GROUP_ICON (14).
	if count := binary.LittleEndian.Uint16(section[14:]); count != 2 {
		t.Fatalf("root entries = %d, want 2", count)
	}
	types := []uint32{
		binary.LittleEndian.Uint32(section[16:]) & 0x7fffffff,
		binary.LittleEndian.Uint32(section[24:]) & 0x7fffffff,
	}
	if types[0] != 3 || types[1] != 14 {
		t.Fatalf("resource types = %v, want [3 14]", types)
	}
	// The group directory names every image the .ico holds.
	groupOffset := binary.LittleEndian.Uint32(section[28:]) & 0x7fffffff
	if groupOffset == 0 || int(groupOffset) >= len(section) {
		t.Fatalf("group icon offset %d is outside the section", groupOffset)
	}
}

func TestWriteSysoRejectsANonWindowsArchitecture(t *testing.T) {
	iconPath := filepath.Join("..", "..", "..", "build", "icons", "zeokeel.ico")
	if _, err := os.Stat(iconPath); err != nil {
		t.Skip("icon not rendered yet")
	}
	if err := WriteSyso(iconPath, filepath.Join(t.TempDir(), "x.syso"), "riscv64"); err == nil {
		t.Fatal("an unsupported architecture was accepted")
	}
}
