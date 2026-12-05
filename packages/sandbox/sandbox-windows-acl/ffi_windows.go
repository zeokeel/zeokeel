//go:build windows

// Port of the binding table of DSH
// packages/sandbox/sandbox-windows-acl/src/ffi.ts. DSH binds every call
// through koffi; this port uses golang.org/x/sys/windows and declares the
// advapi32/kernel32 entry points x/sys does not wrap.

package sandboxwindowsacl

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modAdvapi32 = windows.NewLazySystemDLL("advapi32.dll")
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procCreateRestrictedToken = modAdvapi32.NewProc("CreateRestrictedToken")
	procSetEntriesInAclW      = modAdvapi32.NewProc("SetEntriesInAclW")
	procInitializeAcl         = modAdvapi32.NewProc("InitializeAcl")
	procAddMandatoryAce       = modAdvapi32.NewProc("AddMandatoryAce")
	procSetConsoleCtrlHandler = modKernel32.NewProc("SetConsoleCtrlHandler")
	procGetStartupInfoW       = modKernel32.NewProc("GetStartupInfoW")
)

// lastError returns the Win32 code a failed raw call left (0 when the
// syscall layer reported none).
func lastError(err error) uint32 {
	if code := win32Code(err); code != 0 {
		return code
	}
	if errno, ok := windows.GetLastError().(windows.Errno); ok {
		return uint32(errno)
	}
	return 0
}

func createRestrictedToken(existing windows.Token, flags uint32, restricting []windows.SIDAndAttributes, newToken *windows.Token) error {
	var first *windows.SIDAndAttributes
	if len(restricting) > 0 {
		first = &restricting[0]
	}
	r1, _, err := procCreateRestrictedToken.Call(
		uintptr(existing), uintptr(flags),
		0, 0, // no SIDs disabled
		0, 0, // no privileges deleted
		uintptr(len(restricting)), uintptr(unsafe.Pointer(first)),
		uintptr(unsafe.Pointer(newToken)),
	)
	if r1 == 0 {
		return err
	}
	return nil
}

// setEntriesInAcl calls SetEntriesInAclW; the merged ACL is LocalAlloc'd and
// caller-owned. The result is the direct Win32 code.
func setEntriesInAcl(entries []windows.EXPLICIT_ACCESS, oldAcl *windows.ACL, newAcl **windows.ACL) uint32 {
	r1, _, _ := procSetEntriesInAclW.Call(
		uintptr(len(entries)), uintptr(unsafe.Pointer(&entries[0])),
		uintptr(unsafe.Pointer(oldAcl)), uintptr(unsafe.Pointer(newAcl)),
	)
	return uint32(r1)
}

func initializeAcl(acl uintptr, length uint32, revision uint32) error {
	r1, _, err := procInitializeAcl.Call(acl, uintptr(length), uintptr(revision))
	if r1 == 0 {
		return err
	}
	return nil
}

func addMandatoryAce(acl uintptr, revision, aceFlags, policy uint32, sid *windows.SID) error {
	r1, _, err := procAddMandatoryAce.Call(acl, uintptr(revision), uintptr(aceFlags), uintptr(policy), uintptr(unsafe.Pointer(sid)))
	if r1 == 0 {
		return err
	}
	return nil
}

func setConsoleCtrlHandlerIgnore() error {
	r1, _, err := procSetConsoleCtrlHandler.Call(0, 1)
	if r1 == 0 {
		return err
	}
	return nil
}

// startupInfoW mirrors STARTUPINFOW with the CRT reserved fields exported.
type startupInfoW struct {
	Cb            uint32
	_             *uint16
	Desktop       *uint16
	Title         *uint16
	X             uint32
	Y             uint32
	XSize         uint32
	YSize         uint32
	XCountChars   uint32
	YCountChars   uint32
	FillAttribute uint32
	Flags         uint32
	ShowWindow    uint16
	CbReserved2   uint16
	LpReserved2   *byte
	StdInput      windows.Handle
	StdOutput     windows.Handle
	StdErr        windows.Handle
}

// inheritedDescriptorHandle is uv_get_osfhandle(fd) for a Go process: the OS
// handle the launcher placed at CRT descriptor fd in this process's
// STARTUPINFO lpReserved2 block.
func inheritedDescriptorHandle(fileDescriptor int, label string) (windows.Handle, error) {
	var info startupInfoW
	info.Cb = uint32(unsafe.Sizeof(info))
	_, _, _ = procGetStartupInfoW.Call(uintptr(unsafe.Pointer(&info)))
	var block []byte
	if info.LpReserved2 != nil && info.CbReserved2 > 0 {
		block = unsafe.Slice(info.LpReserved2, int(info.CbReserved2))
	}
	handle, err := decodeInheritedDescriptor(block, fileDescriptor, label)
	return windows.Handle(handle), err
}

// getTempPath resolves the current Windows temporary directory (the UTF-16
// path GetTempPathW reports).
func getTempPath() (string, error) {
	buffer := make([]uint16, tempPathBufferChars)
	length, err := windows.GetTempPath(uint32(len(buffer)), &buffer[0])
	code := uint32(0)
	if length == 0 {
		code = lastError(err)
	}
	return decodeTempPath(buffer, length, code)
}

// sidBytes is a byte view of a SID (DSH reads SIDs at pointer offsets).
func sidBytes(sid *windows.SID) []byte {
	if sid == nil {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(sid)), sid.Len())
}

// aclView is a byte view of a native ACL bounded by its own AclSize header
// (nil for a nil ACL).
func aclView(acl *windows.ACL) []byte {
	if acl == nil {
		return nil
	}
	header := unsafe.Slice((*byte)(unsafe.Pointer(acl)), ACL_HEADER_SIZE)
	size := int(header[2]) | int(header[3])<<8
	if size < ACL_HEADER_SIZE {
		return header
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(acl)), size)
}
