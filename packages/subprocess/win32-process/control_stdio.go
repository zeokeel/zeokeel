// Port of DSH packages/subprocess/win32-process/src/control-stdio.ts.
//
// Windows CRT startup descriptors for a payload with one inherited control pipe.

package win32process

import (
	"encoding/binary"
	"errors"
)

// InheritedControlStdio holds native stdio handles plus the single additional
// descriptor selected by the launcher.
type InheritedControlStdio struct {
	Stdin, Stdout, Stderr uint64
	// ControlFileDescriptor is always 7.
	ControlFileDescriptor int
	ControlHandle         uint64
}

const (
	handleBytes   = 8
	invalidHandle = uint64(0xffff_ffff_ffff_ffff)
	crtFOPEN      = 0x01
	crtFPIPE      = 0x08
	crtFDEV       = 0x40
	fileTypeChar  = 2
	fileTypePipe  = 3
)

// EncodeInheritedControlStdio encodes the CRT's descriptor table
// (STARTUPINFO cbReserved2/lpReserved2) before the child runtime allocates
// descriptors. getFileType is GetFileType for one handle.
func EncodeInheritedControlStdio(getFileType func(handle uint64) uint32, stdio InheritedControlStdio) ([]byte, error) {
	count := stdio.ControlFileDescriptor + 1
	handleOffset := 4 + count
	bytes := make([]byte, handleOffset+count*handleBytes)
	binary.LittleEndian.PutUint32(bytes, uint32(count))
	for index := 0; index < count; index++ {
		binary.LittleEndian.PutUint64(bytes[handleOffset+index*handleBytes:], invalidHandle)
	}
	entries := []struct {
		fd     int
		handle uint64
	}{{0, stdio.Stdin}, {1, stdio.Stdout}, {2, stdio.Stderr}, {stdio.ControlFileDescriptor, stdio.ControlHandle}}
	for _, entry := range entries {
		kind := getFileType(entry.handle)
		if entry.fd == stdio.ControlFileDescriptor && kind != fileTypePipe {
			return nil, errors.New("subprocess control descriptor is not a Windows pipe")
		}
		flags := byte(crtFOPEN)
		switch kind {
		case fileTypePipe:
			flags |= crtFPIPE
		case fileTypeChar:
			flags |= crtFDEV
		}
		bytes[4+entry.fd] = flags
		binary.LittleEndian.PutUint64(bytes[handleOffset+entry.fd*handleBytes:], entry.handle)
	}
	return bytes, nil
}
