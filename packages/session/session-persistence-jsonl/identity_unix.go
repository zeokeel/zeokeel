//go:build !windows

// Go-only: bigint stat identity (node fs.stat {bigint: true}) for POSIX.

package sessionpersistencejsonl

import (
	"os"
	"syscall"
)

func physicalIdentityOf(info os.FileInfo) JsonlPhysicalIdentity {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		ns := info.ModTime().UnixNano()
		return JsonlPhysicalIdentity{Size: info.Size(), MtimeNs: ns, CtimeNs: ns}
	}
	return JsonlPhysicalIdentity{
		Dev:     uint64(st.Dev),
		Ino:     uint64(st.Ino),
		Size:    info.Size(),
		MtimeNs: info.ModTime().UnixNano(),
		CtimeNs: ctimeNs(st),
	}
}
