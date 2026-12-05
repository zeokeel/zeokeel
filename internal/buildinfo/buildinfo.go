// Package buildinfo 是 Go 专属的构建元数据（DSH 没有对应包）：它保存嵌进本构建的
// DSH 发布产物身份——版本与 client build commit，供 host 侧的启动图 release 信息使用。
//
// DSH 的做法（packages/client/modules/src/index.ts 的 ClientModuleRegistry 构造器）：
// 版本读自己的 package.json，commit 取构建期烘进发布产物的
// `process.env.DSH_CLIENT_COMMIT_HASH`——发布后的 Host lib 里是一行字面量
// `const commit = "<sha>"`。ZeoKeel 直接内嵌那份发布产物，所以在收集期
// （tools/dshfrontend）把同一个常量取出来写进 dist/manifest.json 的 `clientCommit`，
// 这里读出来；`-ldflags "-X …/internal/buildinfo.Commit=<sha>"` 可以覆盖，
// 用于品牌版/自定义发布指向自己的 commit。

package buildinfo

import (
	"encoding/json"
	"io/fs"
	"path"
)

// Overrides, set at build time with `-ldflags "-X <pkg>.Version=… -X <pkg>.Commit=…"`.
var (
	// Version overrides the release version published in the boot graph.
	Version string
	// Commit overrides the client build commit published in the boot graph.
	Commit string
)

// FrontendDir is the directory of the collected frontend release inside the
// frontend FS (`frontend/dist`).
const FrontendDir = "dist"

// clientModulesPackage is the package whose Host lib carries the baked commit.
const clientModulesPackage = "@deepseek-ai/dsh-client-modules"

// Release is the host release identity: `version` always, `commit` when the
// build fixed one (DSH `WebBootRelease`).
type Release struct {
	Version string
	Commit  string
}

// FromFrontend resolves the release identity of the embedded published frontend:
// the version pinned in `<dir>/manifest.json` (falling back to the client-modules
// package manifest) and the client build commit the published Host artifact
// fixed at its build. A `-ldflags` override wins for either field.
func FromFrontend(fsys fs.FS, dir string) Release {
	release := Release{Version: Version, Commit: Commit}
	if data, err := fs.ReadFile(fsys, path.Join(dir, "manifest.json")); err == nil {
		var manifest struct {
			Version      string `json:"version"`
			ClientCommit string `json:"clientCommit"`
		}
		if json.Unmarshal(data, &manifest) == nil {
			if release.Version == "" {
				release.Version = manifest.Version
			}
			if release.Commit == "" {
				release.Commit = manifest.ClientCommit
			}
		}
	}
	if release.Version == "" {
		release.Version = PackageVersion(fsys, dir, clientModulesPackage)
	}
	return release
}

// PackageVersion reads `<dir>/packages/<name>/package.json`'s version.
func PackageVersion(fsys fs.FS, dir, name string) string {
	data, err := fs.ReadFile(fsys, path.Join(dir, "packages", name, "package.json"))
	if err != nil {
		return ""
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return ""
	}
	return manifest.Version
}
