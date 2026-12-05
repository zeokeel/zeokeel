// Pure halves of DSH packages/sandbox/sandbox-windows-acl/src/ffi.ts and of
// the control-descriptor lookup DSH's win32-process does through
// uv_get_osfhandle (descriptorHandle).

package sandboxwindowsacl

import (
	"encoding/binary"
	"fmt"
	"unicode/utf16"
)

// tempPathBufferChars is the fixed GetTempPathW buffer: MAX_PATH + 1 UTF-16 units.
const tempPathBufferChars = MAX_PATH + 1

// decodeTempPath decodes what GetTempPathW wrote: length 0 is the caller's
// Win32 failure (lastError), a required length beyond the fixed buffer is
// ERROR_INSUFFICIENT_BUFFER (nothing was written).
func decodeTempPath(buffer []uint16, length uint32, lastError uint32) (string, error) {
	if length == 0 {
		return "", newWin32Error("GetTempPathW", lastError, "")
	}
	if int(length) > len(buffer) {
		return "", newWin32Error("GetTempPathW", ERROR_INSUFFICIENT_BUFFER,
			fmt.Sprintf("required %d chars exceed the %d-char buffer; nothing was written", length, len(buffer)))
	}
	return string(utf16.Decode(buffer[:length])), nil
}

// uvInvalidOSFileHandle / uvInvalidFileDescriptor are libuv's sentinels.
const (
	uvInvalidOSFileHandle   = uint64(0xffff_ffff_ffff_ffff)
	uvInvalidFileDescriptor = uint64(0xffff_ffff_ffff_fffe)
)

// decodeInheritedDescriptor reads one CRT descriptor's OS handle from the
// STARTUPINFO lpReserved2 block (`count:uint32, flags[count]:uint8,
// handles[count]:uint64`) this process was started with — the Go stand-in for
// uv_get_osfhandle(fd). label names the descriptor in the error.
func decodeInheritedDescriptor(block []byte, fileDescriptor int, label string) (uint64, error) {
	invalid := fmt.Errorf("uv_get_osfhandle returned an invalid handle for target %s fd %d", label, fileDescriptor)
	if len(block) < 4 {
		return 0, invalid
	}
	count := int(binary.LittleEndian.Uint32(block))
	handleOffset := 4 + count
	if fileDescriptor >= count || len(block) < handleOffset+count*8 {
		return 0, invalid
	}
	handle := binary.LittleEndian.Uint64(block[handleOffset+fileDescriptor*8:])
	if handle == 0 || handle == uvInvalidOSFileHandle || handle == uvInvalidFileDescriptor {
		return 0, invalid
	}
	return handle, nil
}
