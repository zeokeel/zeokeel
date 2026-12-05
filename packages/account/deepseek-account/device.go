// Part of the port of DSH packages/account/deepseek-account/src/index.ts:
// `deviceOsVersion` and the `device_model` Node `os` reads.

package deepseekaccount

import "runtime"

// nodeArch is Node's `os.arch()`.
func nodeArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	}
	return runtime.GOARCH
}

// deviceOsVersion is the OS identification shared by login and
// credential-free identity reads.
func deviceOsVersion() string { return nodePlatform() + " " + osRelease() }
