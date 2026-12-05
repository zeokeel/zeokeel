// The protocol-registration fragments are packaging inputs, so these tests only
// assert generated fragment content: the bytes the shell produces must equal the
// checked-in packaging/protocol artifacts, and the artifacts the packager
// actually ships (desktop entry, Info.plist) must contain the same blocks.
//
// Regenerate after an intentional change:
//
//	ZEOKEEL_UPDATE_PROTOCOL_GOLDEN=1 go test -tags purego -run Protocol ./apps/desktop/

package main

import (
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// protocolFragmentDir is packaging/protocol next to the package.
const protocolFragmentDir = "../../packaging/protocol"

// protocolGolden compares one generated fragment with its checked-in copy.
func protocolGolden(t *testing.T, name, generated string) string {
	t.Helper()
	path := filepath.Join(protocolFragmentDir, name)
	if os.Getenv("ZEOKEEL_UPDATE_PROTOCOL_GOLDEN") == "1" {
		if err := os.MkdirAll(protocolFragmentDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(generated), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	checkedIn, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s (regenerate with ZEOKEEL_UPDATE_PROTOCOL_GOLDEN=1): %v", path, err)
	}
	if string(checkedIn) != generated {
		t.Fatalf("%s differs from the generated fragment\n--- checked in ---\n%s\n--- generated ---\n%s", path, checkedIn, generated)
	}
	return string(checkedIn)
}

func TestProtocolRegistrationUsesTheShellIdentity(t *testing.T) {
	registration := DefaultProtocolRegistration()
	if registration.Scheme != Scheme || registration.ApplicationID != ApplicationID || registration.ProductName != ProductName {
		t.Fatalf("registration = %+v; want the shell's scheme/application id/product name", registration)
	}
	if registration.Scheme != "zeokeel" {
		t.Fatalf("scheme = %q; the deep links in deeplink.go are zeokeel://", registration.Scheme)
	}
}

func TestLinuxDesktopEntryFragmentIsCheckedIn(t *testing.T) {
	registration := DefaultProtocolRegistration()
	fragment := registration.LinuxDesktopEntryFragment()
	if !strings.Contains(fragment, "MimeType=x-scheme-handler/zeokeel;") || !strings.HasSuffix(fragment, "\n") {
		t.Fatalf("desktop-entry fragment = %q; want a terminated MimeType line", fragment)
	}
	protocolGolden(t, "linux-scheme-handler.desktop.fragment", fragment)

	// The tarball and the deb ship this template, so it must carry the block.
	entry, err := os.ReadFile("../../packaging/linux/zeokeel.desktop.in")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(entry), fragment) {
		t.Fatalf("packaging/linux/zeokeel.desktop.in does not contain the generated scheme block:\n%s", fragment)
	}
}

func TestMacURLTypesFragmentIsCheckedIn(t *testing.T) {
	registration := DefaultProtocolRegistration()
	fragment := registration.MacURLTypesFragment()
	protocolGolden(t, "macos-CFBundleURLTypes.plist.fragment", fragment)

	// The bundle skeleton must carry the same block, and the block must be
	// well-formed XML on its own (a plist dict body).
	plist, err := os.ReadFile("../../packaging/macos/Info.plist.in")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plist), fragment) {
		t.Fatalf("packaging/macos/Info.plist.in does not contain the generated CFBundleURLTypes block:\n%s", fragment)
	}
	document := "<?xml version=\"1.0\"?><plist version=\"1.0\"><dict>\n" + fragment + "</dict></plist>"
	decoder := xml.NewDecoder(strings.NewReader(document))
	dicts := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("CFBundleURLTypes fragment is not well-formed plist XML: %v\n%s", err, document)
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "dict" {
			dicts++
		}
	}
	// One dict wraps the fragment (the plist itself), one is the URL type.
	if dicts != 2 {
		t.Fatalf("fragment declares %d dicts in total; want the wrapper and one URL type", dicts)
	}
}

func TestWindowsRegistryFragmentIsPerUserAndCheckedIn(t *testing.T) {
	registration := DefaultProtocolRegistration()
	fragment := registration.WindowsRegistryFragment(registration.ExecPlaceholder)
	protocolGolden(t, "windows-zeokeel-protocol.reg", fragment)

	for _, want := range []string{
		"Windows Registry Editor Version 5.00",
		"[HKEY_CURRENT_USER\\Software\\Classes\\zeokeel]",
		"\"URL Protocol\"=\"\"",
		"\\zeokeel\\shell\\open\\command]",
		"\\\"@EXEC@\\\" \\\"%1\\\"",
	} {
		if !strings.Contains(fragment, want) {
			t.Fatalf("registry fragment is missing %q:\n%s", want, fragment)
		}
	}
	if strings.Contains(fragment, "HKEY_LOCAL_MACHINE") || strings.Contains(fragment, "HKLM") {
		t.Fatal("registry fragment touches HKLM; a portable exe must register per user only")
	}

	// A real path is escaped for a quoted registry value.
	escaped := registration.WindowsRegistryFragment(`C:\Program Files\ZeoKeel\ZeoKeel.exe`)
	if !strings.Contains(escaped, `@="\"C:\\Program Files\\ZeoKeel\\ZeoKeel.exe\",0"`) {
		t.Fatalf("escaped DefaultIcon value is wrong:\n%s", escaped)
	}
	if strings.Contains(escaped, "\"\\\"@EXEC@\\\"") {
		t.Fatalf("a concrete path must replace the placeholder in the command value:\n%s", escaped)
	}
}

func TestProtocolInstructionsCoverEveryPackagedPlatform(t *testing.T) {
	registration := DefaultProtocolRegistration()
	for _, goos := range []string{"linux", "darwin", "windows"} {
		instructions := registration.ProtocolInstructions(goos)
		if !strings.Contains(instructions, "zeokeel") {
			t.Fatalf("%s instructions do not mention the scheme:\n%s", goos, instructions)
		}
	}
	if linux := registration.ProtocolInstructions("linux"); !strings.Contains(linux, "xdg-mime query default x-scheme-handler/zeokeel") {
		t.Fatalf("linux instructions lack the verification command:\n%s", linux)
	}
	if windows := registration.ProtocolInstructions("windows"); !strings.Contains(windows, "reg query HKCU\\Software\\Classes\\zeokeel") {
		t.Fatalf("windows instructions lack the verification command:\n%s", windows)
	}
	if unsupported := registration.ProtocolInstructions("plan9"); !strings.Contains(unsupported, "no protocol registration") {
		t.Fatalf("unsupported platform instructions = %q", unsupported)
	}
}
