//go:build windows

// Ports the ABI-size case of DSH
// packages/subprocess/win32-process/tests/ffi.spec.ts ("matches the verified
// x64 structure sizes"). It runs on a Windows runner; on Linux the file is
// compiled by `GOOS=windows go vet` only.

package win32process

import (
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestAbiStructureLayoutsMatchTheVerifiedSizes(t *testing.T) {
	if got := unsafe.Sizeof(startupInfo{}); got != STARTUPINFOW_SIZE {
		t.Fatalf("startupInfo is %d bytes, DSH verifies %d", got, STARTUPINFOW_SIZE)
	}
	if got := unsafe.Sizeof(windows.StartupInfo{}); got != STARTUPINFOW_SIZE {
		t.Fatalf("x/sys StartupInfo is %d bytes, DSH verifies %d", got, STARTUPINFOW_SIZE)
	}
	if got := unsafe.Sizeof(windows.ProcessInformation{}); got != PROCESS_INFORMATION_SIZE {
		t.Fatalf("ProcessInformation is %d bytes, DSH verifies %d", got, PROCESS_INFORMATION_SIZE)
	}
	// The CRT reserved fields the control-pipe launch depends on must sit at
	// the offsets CreateProcessW documents (x64: wShowWindow at 0x40, cbReserved2
	// at 0x42 — DSH ffi.ts declares both as uint16).
	if offset := unsafe.Offsetof(startupInfo{}.CbReserved2); offset != 0x42 {
		t.Fatalf("cbReserved2 offset %#x", offset)
	}
	if offset := unsafe.Offsetof(startupInfo{}.LpReserved2); offset != 0x48 {
		t.Fatalf("lpReserved2 offset %#x", offset)
	}
}

func TestFormatMessageProducesTheExactWin32Text(t *testing.T) {
	// ERROR_ACCESS_DENIED is 5 on every Windows version.
	if text := errorText(5); text == "" || text == "Access is denied.\r\n" {
		t.Fatalf("errorText(5) = %q", text)
	}
	if text := detailOrErrorText(5, ""); text == "" {
		t.Fatal("an empty detail must fall back to the system text")
	}
	if text := detailOrErrorText(5, "subject"); text != "subject" {
		t.Fatalf("explicit detail replaced: %q", text)
	}
	if text := errorText(0xdeadbeef); text != "" {
		t.Fatalf("unknown code produced %q", text)
	}
}
