// Ports DSH packages/subprocess/win32-process/tests/{quote,ffi}.spec.ts
// (portable cases); the native round-trips run only on Windows.

package win32process

import (
	"encoding/binary"
	"errors"
	"testing"
	"unicode/utf16"

	dsherror "github.com/zeokeel/zeokeel/packages/util/error"
)

func TestQuoteArg(t *testing.T) {
	cases := [][2]string{
		{"", `""`},
		{"a", "a"},
		{"a b", `"a b"`},
		{`a"b`, `"a\"b"`},
		{`a\b`, `a\b`},
		{`a b\`, `"a b\\"`},
		{`a b\\`, `"a b\\\\"`},
		{`a\\"b`, `"a\\\\\"b"`},
	}
	for _, c := range cases {
		if got := QuoteArg(c[0]); got != c[1] {
			t.Errorf("QuoteArg(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestBuildsOneCreateProcessCommandLineWithoutShellInterpretation(t *testing.T) {
	got := BuildCommandLine(`C:\Program Files\tool.exe`, []string{"a b", "c"})
	if got != `"C:\Program Files\tool.exe" "a b" c` {
		t.Fatal(got)
	}
}

func TestFormatsTheExactWin32Error(t *testing.T) {
	err := NewWin32Error("CloseHandle", 6, "")
	if err.Error() != "CloseHandle failed (Win32 6)" {
		t.Fatal(err.Error())
	}
	var harness *dsherror.HarnessError
	if !errors.As(err, &harness) || harness.Name != "Win32Error" || harness.Code != WIN32_ERROR || err.API != "CloseHandle" || err.Win32Code != 6 {
		t.Fatalf("%#v", err)
	}
	if NewWin32Error("CreateProcessW", 2, "command: x").Error() != "CreateProcessW failed (Win32 2): command: x" {
		t.Fatal("detail")
	}
}

func TestEncodesASortedDoubleNulTerminatedEnvironmentBlock(t *testing.T) {
	block := EncodeWindowsEnvironment(map[string]string{"b": "2", "A": "1"})
	want := append(utf16.Encode([]rune("A=1\x00b=2\x00")), 0)
	if string(utf16.Decode(block)) != string(utf16.Decode(want)) {
		t.Fatalf("%q", string(utf16.Decode(block)))
	}
}

func TestEncodesTheCrtDescriptorTableForTheControlPipe(t *testing.T) {
	types := map[uint64]uint32{10: fileTypeChar, 11: fileTypePipe, 12: 1, 13: fileTypePipe}
	bytes, err := EncodeInheritedControlStdio(func(h uint64) uint32 { return types[h] }, InheritedControlStdio{
		Stdin: 10, Stdout: 11, Stderr: 12, ControlFileDescriptor: 7, ControlHandle: 13,
	})
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint32(bytes) != 8 || len(bytes) != 4+8+8*8 {
		t.Fatal("count/size")
	}
	if bytes[4] != crtFOPEN|crtFDEV || bytes[5] != crtFOPEN|crtFPIPE || bytes[6] != crtFOPEN || bytes[7] != 0 || bytes[11] != crtFOPEN|crtFPIPE {
		t.Fatalf("flags %v", bytes[4:12])
	}
	if binary.LittleEndian.Uint64(bytes[12+3*8:]) != invalidHandle || binary.LittleEndian.Uint64(bytes[12+7*8:]) != 13 {
		t.Fatal("handles")
	}
	types[13] = fileTypeChar
	if _, err := EncodeInheritedControlStdio(func(h uint64) uint32 { return types[h] }, InheritedControlStdio{
		Stdin: 10, Stdout: 11, Stderr: 12, ControlFileDescriptor: 7, ControlHandle: 13,
	}); err == nil || err.Error() != "subprocess control descriptor is not a Windows pipe" {
		t.Fatal(err)
	}
}
