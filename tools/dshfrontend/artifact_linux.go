// 平台相关的文件身份（Linux）：DSH client-modules 用 stat 的 mtimeMs / ctimeMs /
// size 计算 client bundle 的 rev，这里记录秒+纳秒，运行期换算成同口径的毫秒浮点。

package main

import (
	"os"
	"syscall"
)

// artifactIdentity reads the bundle's filesystem identity.
func artifactIdentity(bundlePath string) (artifactRecord, bool) {
	info, err := os.Stat(bundlePath)
	if err != nil {
		return artifactRecord{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return artifactRecord{}, false
	}
	return artifactRecord{
		MTime: [2]int64{st.Mtim.Sec, st.Mtim.Nsec},
		CTime: [2]int64{st.Ctim.Sec, st.Ctim.Nsec},
		Size:  info.Size(),
	}, true
}
