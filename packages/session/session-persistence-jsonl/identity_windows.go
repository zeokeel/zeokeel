//go:build windows

// Go-only: stat identity on Windows. Node reports the volume serial and file
// index as dev/ino; os.FileInfo exposes neither without an open handle, so
// the revision uses size and timestamps (creation time stands in for ctime).

package sessionpersistencejsonl

import (
	"os"
	"syscall"
)

func physicalIdentityOf(info os.FileInfo) JsonlPhysicalIdentity {
	id := JsonlPhysicalIdentity{Size: info.Size(), MtimeNs: info.ModTime().UnixNano()}
	if data, ok := info.Sys().(*syscall.Win32FileAttributeData); ok {
		id.CtimeNs = data.CreationTime.Nanoseconds()
	}
	return id
}
