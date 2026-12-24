#!/bin/sh
# PR 快速门禁里的“核心集成”子集：迁移、RLS/权限、写入管道、工作流、契约与初始化/升级。
# 完整 Go 集成与 test/e2e 仍由夜间/手动/发布前的 test-go 运行。
set -eu
GO=${GO:-go}
FLAGS="-tags ne -count=1 -p 4"

# 大应用规模预算测试（TestLargeApp*Budget，按墙钟计时）与数据库密集的包并行时会被挤慢，放到最后单独跑。
$GO test $FLAGS -timeout 15m -skip 'TestLargeApp.*Budget' \
	./internal/store ./internal/authz ./internal/data ./internal/workflow \
	./internal/schema ./internal/schema/exec ./internal/auth ./test/conformance
$GO test $FLAGS -timeout 10m -run 'TestContractAllSpecs|TestAppCreateV2' ./internal/platform
$GO test $FLAGS -timeout 10m -run 'TestInit_CreatesDeployment|TestUpgrade' ./cmd/zeokeel
$GO test $FLAGS -timeout 10m -run 'TestCompositeEndToEnd' ./cmd/zeokeel/internal/adapt
$GO test $FLAGS -timeout 10m -run 'TestLargeApp.*Budget' ./internal/schema
