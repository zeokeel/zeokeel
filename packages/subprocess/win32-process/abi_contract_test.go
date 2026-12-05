// Ports the portable half of DSH
// packages/subprocess/win32-process/tests/ffi.spec.ts ("matches the verified
// x64 structure sizes") and tests/quote.spec.ts: the ABI constant table is
// asserted here on every host, so a wrong constant fails Linux CI instead of
// waiting for a Windows runner. The live-structure assertions
// (startupInfoType().size, PROCESS_INFORMATION_SIZE) stay in
// abi_windows_test.go because they need real Win32 calls.

package win32process

import "testing"

func TestAbiConstantsMatchTheVerifiedX64Table(t *testing.T) {
	cases := []struct {
		name  string
		value uint64
		want  uint64
	}{
		{"STARTF_USESTDHANDLES", STARTF_USESTDHANDLES, 0x00000100},
		{"STARTF_USESHOWWINDOW", STARTF_USESHOWWINDOW, 0x00000001},
		{"SW_HIDE", SW_HIDE, 0},
		{"HANDLE_FLAG_INHERIT", HANDLE_FLAG_INHERIT, 0x1},
		{"INFINITE", INFINITE, 0xFFFFFFFF},
		{"WAIT_TIMEOUT", WAIT_TIMEOUT, 258},
		{"CREATE_SUSPENDED", CREATE_SUSPENDED, 0x4},
		{"CREATE_UNICODE_ENVIRONMENT", CREATE_UNICODE_ENVIRONMENT, 0x400},
		{"ERROR_INSUFFICIENT_BUFFER", ERROR_INSUFFICIENT_BUFFER, 122},
		{"ERROR_BROKEN_PIPE", ERROR_BROKEN_PIPE, 109},
		{"ERROR_NO_DATA", ERROR_NO_DATA, 232},
		{"JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE", JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE, 0x00002000},
		{"JobObjectBasicAccountingInformation", JobObjectBasicAccountingInformation, 1},
		{"JobObjectExtendedLimitInformation", JobObjectExtendedLimitInformation, 9},
		{"JOBOBJECT_BASIC_ACCOUNTING_SIZE", JOBOBJECT_BASIC_ACCOUNTING_SIZE, 48},
		{"JOBOBJECT_BASIC_ACCOUNTING_ACTIVE_PROCESSES_OFFSET", JOBOBJECT_BASIC_ACCOUNTING_ACTIVE_PROCESSES_OFFSET, 40},
		{"JOBOBJECT_EXTENDED_LIMIT_SIZE", JOBOBJECT_EXTENDED_LIMIT_SIZE, 144},
		{"JOBOBJECT_EXTENDED_LIMIT_FLAGS_OFFSET", JOBOBJECT_EXTENDED_LIMIT_FLAGS_OFFSET, 16},
		{"STARTUPINFOW_SIZE", STARTUPINFOW_SIZE, 104},
		{"PROCESS_INFORMATION_SIZE", PROCESS_INFORMATION_SIZE, 24},
	}
	for _, c := range cases {
		if c.value != c.want {
			t.Errorf("%s = %#x, want %#x", c.name, c.value, c.want)
		}
	}
}

func TestJobAccountingOffsetsStayInsideTheirRecords(t *testing.T) {
	// The Windows reader fetches the whole record then reads the flag/count
	// at these offsets; an offset outside the record would read unrelated
	// memory instead of failing.
	if JOBOBJECT_BASIC_ACCOUNTING_ACTIVE_PROCESSES_OFFSET+4 > JOBOBJECT_BASIC_ACCOUNTING_SIZE {
		t.Fatalf("ActiveProcesses offset %d does not fit a %d-byte record",
			JOBOBJECT_BASIC_ACCOUNTING_ACTIVE_PROCESSES_OFFSET, JOBOBJECT_BASIC_ACCOUNTING_SIZE)
	}
	if JOBOBJECT_EXTENDED_LIMIT_FLAGS_OFFSET+4 > JOBOBJECT_EXTENDED_LIMIT_SIZE {
		t.Fatalf("LimitFlags offset %d does not fit a %d-byte record",
			JOBOBJECT_EXTENDED_LIMIT_FLAGS_OFFSET, JOBOBJECT_EXTENDED_LIMIT_SIZE)
	}
	// The extended record embeds BasicLimitInformation; the flags field sits
	// at the start of that structure, after the 16-byte PerProcessUserTime...
	if JOBOBJECT_EXTENDED_LIMIT_FLAGS_OFFSET == 0 {
		t.Fatal("LimitFlags must not alias the record header")
	}
	if STARTUPINFOW_SIZE <= PROCESS_INFORMATION_SIZE {
		t.Fatal("STARTUPINFOW must be larger than PROCESS_INFORMATION")
	}
}

func TestAbiFlagsComposeTheSpawnStartupInfo(t *testing.T) {
	// dwFlags = STARTF_USESTDHANDLES | STARTF_USESHOWWINDOW and
	// wShowWindow = SW_HIDE is the exact STARTUPINFO the restricted-token
	// launch fills; the combination is asserted here for every host.
	if got := STARTF_USESTDHANDLES | STARTF_USESHOWWINDOW; got != 0x101 {
		t.Fatalf("dwFlags %#x", got)
	}
	if SW_HIDE != 0 {
		t.Fatalf("wShowWindow %#x", SW_HIDE)
	}
	// CreateProcess flags for the suspended, UTF-16-environment launch.
	if got := CREATE_SUSPENDED | CREATE_UNICODE_ENVIRONMENT; got != 0x404 {
		t.Fatalf("creationFlags %#x", got)
	}
}

func TestEncodeInheritedControlStdioFlagsEveryFileType(t *testing.T) {
	const fileTypeUnknown = 0
	types := map[uint64]uint32{20: fileTypeChar, 21: fileTypePipe, 22: fileTypeUnknown, 23: fileTypePipe}
	block, err := EncodeInheritedControlStdio(func(handle uint64) uint32 { return types[handle] }, InheritedControlStdio{
		Stdin: 20, Stdout: 21, Stderr: 22, ControlFileDescriptor: 7, ControlHandle: 23,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]byte{
		0: crtFOPEN | crtFDEV,  // FILE_TYPE_CHAR
		1: crtFOPEN | crtFPIPE, // FILE_TYPE_PIPE
		2: crtFOPEN,            // unknown: open, no device/pipe flag
		7: crtFOPEN | crtFPIPE, // the control pipe
	}
	for fd, flags := range want {
		if block[4+fd] != flags {
			t.Errorf("descriptor %d flags %#x, want %#x", fd, block[4+fd], flags)
		}
	}
	// The control descriptor is the only one that must be a pipe.
	if _, err := EncodeInheritedControlStdio(func(uint64) uint32 { return fileTypeUnknown }, InheritedControlStdio{
		Stdin: 1, Stdout: 2, Stderr: 3, ControlFileDescriptor: 7, ControlHandle: 4,
	}); err == nil {
		t.Fatal("an unknown-type control handle was accepted")
	}
}

func TestTrimSystemMessageUsesTheJavaScriptWhitespaceSet(t *testing.T) {
	cases := [][2]string{
		{"\u1680message\u1680", "message"},
		{"\u2000m\u200a", "m"},
		{"\u2028m\u2029", "m"},
		{"\u202fm\u205f", "m"},
		{"\u3000m\u3000", "m"},
		{"\ufeffm\ufeff", "m"},
		// U+0085 NEL is not ECMAScript WhiteSpace; Go's unicode.IsSpace would
		// strip it, so it must survive.
		{"\u0085message\u0085", "\u0085message\u0085"},
		// U+180E is no longer WhiteSpace in ECMAScript.
		{"\u180emessage", "\u180emessage"},
	}
	for _, c := range cases {
		if got := TrimSystemMessage(c[0]); got != c[1] {
			t.Errorf("TrimSystemMessage(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}
