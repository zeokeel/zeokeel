// Package nodeos is Go-only glue for the Node `process` and `fs` facts the
// CLI app plugins (dsh-dingtalk, dsh-feishu, dsh-tencent-meeting, dsh-wecom)
// read: `process.platform`, `process.arch`, and `fs.accessSync(path,
// constants.X_OK)`.
package nodeos

import "runtime"

// Platform is Node's `process.platform`: `win32` on Windows, the GOOS otherwise.
func Platform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}

// Arch is Node's `process.arch`: `x64` for amd64, `ia32` for 386, the GOARCH
// otherwise.
func Arch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	default:
		return runtime.GOARCH
	}
}
