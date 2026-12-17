#!/usr/bin/env bash
# 供 CMake target test-sandbox-root 调用（CI test-sandbox-root job）：以 root 跑需要 user namespace / overlay /
# veth / nftables 的真实沙箱集成测试。临时目录由 CI 设置 SBX_TMP（必须 0755）。
set -euo pipefail
GO=${GO:-go}
sbx_tmp=${SBX_TMP:?需要设置 SBX_TMP（0755 临时目录）}
rootenv=(
  env
  "PATH=$PATH"
  "HOME=$HOME"
  "GOFLAGS=${GOFLAGS:-}"
  "GOCACHE=$(${GO} env GOCACHE)"
  "GOMODCACHE=$(${GO} env GOMODCACHE)"
  "TMPDIR=${sbx_tmp}"
  "GOTMPDIR=${sbx_tmp}"
  "ZEOKEEL_SANDBOX_TESTDIR=${sbx_tmp}"
  "ZEOKEEL_TEST_REAL_ROOTFS=${ZEOKEEL_TEST_REAL_ROOTFS:-}"
)
sudo "${rootenv[@]}" "${GO}" test -tags ne -count=1 -timeout 30m -v ./internal/sandbox/ 2>&1 | tee sandbox-root.log
sudo "${rootenv[@]}" "${GO}" test -tags ne -count=1 -timeout 30m -v \
  -run 'TestSandboxEngine|TestRuntime' ./internal/platform/ 2>&1 | tee -a sandbox-root.log
