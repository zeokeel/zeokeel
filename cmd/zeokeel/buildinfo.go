package main

import (
	"runtime"
	"runtime/debug"
)

// 构建信息，由 -ldflags 注入：
//
//	go build -ldflags "-X main.version=1.0.0 -X main.commit=$(git rev-parse --short HEAD) -X main.buildTime=$(date -u +%FT%TZ)"
//
// 未注入时从 debug.ReadBuildInfo 读取（模块版本、vcs.revision、vcs.time）。
var (
	version   = ""
	commit    = ""
	buildTime = ""
)

// 支持的 PostgreSQL 范围（第 2.1 节）与 DSL 版本（第 5.2.3 节）。
const supportedPG = "19.x（最低 19.0）"

var dslVersions = []string{"v1alpha1", "v1"}

type buildInfo struct {
	Version   string
	Commit    string
	BuildTime string
	GoVersion string
}

func readBuildInfo() buildInfo {
	bi := buildInfo{Version: version, Commit: commit, BuildTime: buildTime, GoVersion: runtime.Version()}
	if info, ok := debug.ReadBuildInfo(); ok {
		if bi.Version == "" && info.Main.Version != "" && info.Main.Version != "(devel)" {
			bi.Version = info.Main.Version
		}
		for _, s := range info.Settings {
			switch s.Key {
			case "vcs.revision":
				if bi.Commit == "" {
					bi.Commit = s.Value
				}
			case "vcs.time":
				if bi.BuildTime == "" {
					bi.BuildTime = s.Value
				}
			}
		}
	}
	if bi.Version == "" {
		bi.Version = "dev"
	}
	if bi.Commit == "" {
		bi.Commit = "unknown"
	}
	if bi.BuildTime == "" {
		bi.BuildTime = "unknown"
	}
	return bi
}
