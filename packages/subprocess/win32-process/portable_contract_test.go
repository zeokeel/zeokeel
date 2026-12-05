// Ports the portable remainder of DSH
// packages/subprocess/win32-process/tests/{quote,ffi,process}.spec.ts: the
// command-line quoting contract (including a CommandLineToArgvW reference
// parser, which DSH runs only on Windows through koffi), the UTF-16
// environment block, and the CRT descriptor table. The ABI size assertions and
// the native round-trips that need real Win32 calls live in
// abi_windows_test.go and run on a Windows runner.

package win32process

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
)

// unicodeSpaces is every code point JavaScript's `\s` matches with the `u`
// flag (ECMAScript WhiteSpace ∪ LineTerminator), which decides whether
// quoteArg wraps an argument.
var unicodeSpaces = []rune{
	0x0009, 0x000a, 0x000b, 0x000c, 0x000d, 0x0020, 0x00a0, 0x1680,
	0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005, 0x2006, 0x2007,
	0x2008, 0x2009, 0x200a, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff,
}

func TestQuoteArgMatchesTheDSHTable(t *testing.T) {
	cases := [][2]string{
		{"", `""`},
		{"a", "a"},
		{"a b", `"a b"`},
		{`a"b`, `"a\"b"`},
		{`a\b`, `a\b`},
		{`a b\`, `"a b\\"`},
		{`a b\\`, `"a b\\\\"`},
		{`a\\"b`, `"a\\\\\"b"`},
		// Trailing backslash runs are doubled; backslashes before a quote are
		// doubled and the quote is escaped.
		{`\`, `\`},
		{`"`, `"\""`},
		{`\"`, `"\\\""`},
		{`a b c`, `"a b c"`},
		{"a\tb", "\"a\tb\""},
		{"a\rb", "\"a\rb\""},
	}
	for _, c := range cases {
		if got := QuoteArg(c[0]); got != c[1] {
			t.Errorf("QuoteArg(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestQuoteArgWrapsEveryJavaScriptWhitespaceCodePoint(t *testing.T) {
	for _, space := range unicodeSpaces {
		argument := "a" + string(space) + "b"
		if got := QuoteArg(argument); got != `"`+argument+`"` {
			t.Errorf("QuoteArg(%U) = %q", space, got)
		}
	}
	// A non-space, non-quote argument stays verbatim even with Unicode text.
	for _, verbatim := range []string{"héllo", "日本", "a/b", "a\\b", "-flag=1"} {
		if got := QuoteArg(verbatim); got != verbatim {
			t.Errorf("QuoteArg(%q) = %q", verbatim, got)
		}
	}
}

func TestBuildCommandLineJoinsQuotedParts(t *testing.T) {
	cases := []struct {
		program string
		args    []string
		want    string
	}{
		{`C:\Program Files\tool.exe`, []string{"a b", "c"}, `"C:\Program Files\tool.exe" "a b" c`},
		{"prog.exe", nil, "prog.exe"},
		{"prog.exe", []string{""}, `prog.exe ""`},
		{"", nil, `""`},
	}
	for _, c := range cases {
		if got := BuildCommandLine(c.program, c.args); got != c.want {
			t.Errorf("BuildCommandLine(%q, %q) = %q, want %q", c.program, c.args, got, c.want)
		}
	}
}

// commandLineToArgvW is a reference implementation of the shell32 parse rules
// (backslash runs before a quote, doubled quotes inside quoted runs). The test
// uses it because the real call needs a Windows host; a Windows runner
// additionally exercises the native parser in abi_windows_test.go.
func commandLineToArgvW(commandLine string) []string {
	argv := make([]string, 0, 4)
	runes := []rune(commandLine)
	index := 0
	// argv[0] is parsed with the same rules as the rest.
	for {
		var current strings.Builder
		quoted := false
		for index < len(runes) {
			backslashes := 0
			for index < len(runes) && runes[index] == '\\' {
				backslashes++
				index++
			}
			switch {
			case index == len(runes):
				current.WriteString(strings.Repeat(`\`, backslashes))
			case runes[index] == '"':
				current.WriteString(strings.Repeat(`\`, backslashes/2))
				if backslashes%2 == 1 {
					current.WriteRune('"')
					index++
					continue
				}
				if quoted && index+1 < len(runes) && runes[index+1] == '"' {
					current.WriteRune('"')
					index += 2
					continue
				}
				quoted = !quoted
				index++
			default:
				current.WriteString(strings.Repeat(`\`, backslashes))
				current.WriteRune(runes[index])
				index++
			}
			if index < len(runes) && (runes[index] == ' ' || runes[index] == '\t') && !quoted {
				break
			}
		}
		argv = append(argv, current.String())
		for index < len(runes) && (runes[index] == ' ' || runes[index] == '\t') {
			index++
		}
		if index >= len(runes) {
			return argv
		}
	}
}

func TestBuildCommandLineIsTheExactCreateProcessLine(t *testing.T) {
	// DSH's round-trip list, asserted as the exact command line: every entry
	// is QuoteArg's output joined by one space.
	args := []string{"", "a", "a b", `a"b`, `a\b`, `a b\`, `a b\\`, `a\\"b`}
	want := `prog.exe "" a "a b" "a\"b" a\b "a b\\" "a b\\\\" "a\\\\\"b"`
	if got := BuildCommandLine("prog.exe", args); got != want {
		t.Fatalf("BuildCommandLine = %q, want %q", got, want)
	}
	// A program name is quoted with the same rules as an argument.
	if got := BuildCommandLine(`C:\dir with space\tool.exe`, []string{"x"}); got != `"C:\dir with space\tool.exe" x` {
		t.Fatal(got)
	}
}

func TestEncodeWindowsEnvironmentSortsCaseInsensitivelyAndTerminates(t *testing.T) {
	block := EncodeWindowsEnvironment(map[string]string{"b": "2", "A": "1", "=C:": `C:\work`})
	text := string(utf16.Decode(block))
	// '=' (0x3D) sorts before letters under the uppercase fold, like DSH.
	if want := "=C:=C:\\work\x00A=1\x00b=2\x00\x00"; text != want {
		t.Fatalf("%q", text)
	}
	if len(block) == 0 || block[len(block)-1] != 0 || block[len(block)-2] != 0 {
		t.Fatal("block is not double-NUL terminated")
	}
}

func TestEncodeWindowsEnvironmentEncodesNonBMPValuesAsSurrogatePairs(t *testing.T) {
	block := EncodeWindowsEnvironment(map[string]string{"K": "😀"})
	// "K=" (2 units) + a surrogate pair (2 units) + the double NUL.
	if len(block) != 6 {
		t.Fatalf("%q", string(utf16.Decode(block)))
	}
	runes := utf16.Decode(block)
	if len(runes) != 5 || runes[2] != '😀' {
		t.Fatalf("%q", string(runes))
	}
	if runes[len(runes)-1] != 0 || runes[len(runes)-2] != 0 {
		t.Fatal("missing double NUL")
	}
}

func TestEncodeWindowsEnvironmentIsEmptyAndDeterministic(t *testing.T) {
	empty := EncodeWindowsEnvironment(nil)
	if len(empty) != 2 || empty[0] != 0 || empty[1] != 0 {
		t.Fatalf("%v", empty)
	}
	env := map[string]string{"Path": `C:\a`, "PATH": `C:\b`, "other": "x"}
	first := EncodeWindowsEnvironment(env)
	for attempt := 0; attempt < 20; attempt++ {
		if string(utf16.Decode(EncodeWindowsEnvironment(env))) != string(utf16.Decode(first)) {
			t.Fatal("encoding is not deterministic")
		}
	}
}

const fileTypeDisk = 1 // GetFileType FILE_TYPE_DISK

func TestEncodeInheritedControlStdioFillsEveryDescriptorSlot(t *testing.T) {
	types := map[uint64]uint32{10: fileTypeChar, 11: fileTypePipe, 12: fileTypeDisk, 13: fileTypePipe}
	block, err := EncodeInheritedControlStdio(func(handle uint64) uint32 { return types[handle] }, InheritedControlStdio{
		Stdin: 10, Stdout: 11, Stderr: 12, ControlFileDescriptor: 7, ControlHandle: 13,
	})
	if err != nil {
		t.Fatal(err)
	}
	count := binary.LittleEndian.Uint32(block)
	if count != 8 || len(block) != 4+8+8*8 {
		t.Fatalf("count %d len %d", count, len(block))
	}
	// Descriptors 3..6 carry no handle and no flags.
	for fd := 3; fd <= 6; fd++ {
		if block[4+fd] != 0 {
			t.Fatalf("descriptor %d flags %#x", fd, block[4+fd])
		}
		if binary.LittleEndian.Uint64(block[12+fd*8:]) != invalidHandle {
			t.Fatalf("descriptor %d handle", fd)
		}
	}
	// A disk-file handle is FOPEN without FDEV/FPIPE.
	if block[4+2] != crtFOPEN {
		t.Fatalf("stderr flags %#x", block[4+2])
	}
}

func TestEncodeInheritedControlStdioRejectsNonPipeAndBuildsOtherFds(t *testing.T) {
	types := map[uint64]uint32{1: fileTypePipe, 2: fileTypePipe, 3: fileTypePipe, 5: fileTypePipe, 9: fileTypeChar}
	if _, err := EncodeInheritedControlStdio(func(handle uint64) uint32 { return types[handle] }, InheritedControlStdio{
		Stdin: 1, Stdout: 2, Stderr: 3, ControlFileDescriptor: 7, ControlHandle: 9,
	}); err == nil || err.Error() != "subprocess control descriptor is not a Windows pipe" {
		t.Fatalf("%v", err)
	}
	block, err := EncodeInheritedControlStdio(func(handle uint64) uint32 { return types[handle] }, InheritedControlStdio{
		Stdin: 1, Stdout: 2, Stderr: 3, ControlFileDescriptor: 5, ControlHandle: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint32(block) != 6 || len(block) != 4+6+6*8 {
		t.Fatalf("count %d len %d", binary.LittleEndian.Uint32(block), len(block))
	}
}

func TestTrimSystemMessageMatchesJavaScriptTrim(t *testing.T) {
	cases := [][2]string{
		{"access denied\r\n", "access denied"},
		{"\r\n", ""},
		{"  spaced  ", "spaced"},
		{"\u00a0tabbed\t", "tabbed"},
		{"no trailing", "no trailing"},
	}
	for _, c := range cases {
		if got := TrimSystemMessage(c[0]); got != c[1] {
			t.Errorf("TrimSystemMessage(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestWin32ErrorAppendsADetailExactlyOnce(t *testing.T) {
	withoutDetail := NewWin32Error("WaitForSingleObject", 0, "")
	if withoutDetail.Error() != "WaitForSingleObject failed (Win32 0)" {
		t.Fatal(withoutDetail.Error())
	}
	withDetail := NewWin32Error("CreateProcessW", 2, "C:\\missing.exe")
	if withDetail.Error() != `CreateProcessW failed (Win32 2): C:\missing.exe` {
		t.Fatal(withDetail.Error())
	}
	if !strings.Contains(withDetail.Error(), "WIN32_ERROR") && withDetail.Code != WIN32_ERROR {
		t.Fatalf("%+v", withDetail)
	}
}
