# 静态检查与安全/许可证目标。
add_custom_target(fmt-check
  COMMAND "${CMAKE_COMMAND}" "-DGOFMT_EXECUTABLE=${GOFMT_EXECUTABLE}"
    -P "${CMAKE_SOURCE_DIR}/cmake/CheckGofmt.cmake"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(vet
  COMMAND "${GO_EXECUTABLE}" vet -tags ne ./...
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(archcheck
  COMMAND "${GO_EXECUTABLE}" run ./tools/archcheck
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(versioncheck
  COMMAND "${GO_EXECUTABLE}" run ./tools/versioncheck
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(routecheck
  COMMAND "${GO_EXECUTABLE}" run ./tools/routecheck
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(speccheck)
add_dependencies(speccheck versioncheck routecheck)

add_custom_target(lint)
add_dependencies(lint fmt-check vet archcheck)

add_custom_target(fmt
  COMMAND "${GOFMT_EXECUTABLE}" -w cmd internal tools test
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  VERBATIM)

add_custom_target(staticcheck
  COMMAND "${GO_EXECUTABLE}" run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -tags ne ./...
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(govulncheck
  COMMAND "${GO_EXECUTABLE}" run golang.org/x/vuln/cmd/govulncheck@v1.10.0 -tags ne ./...
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(go-licenses
  COMMAND "${GO_EXECUTABLE}" run github.com/google/go-licenses/v2@v2.0.1 check ./...
    --allowed_licenses=MIT,BSD-2-Clause,BSD-3-Clause,Apache-2.0,ISC,PostgreSQL,Zlib,0BSD,Unlicense,LicenseRef-MIT-Lucent,LicenseRef-scancode-google-patent-license-golang
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(check-go)
add_dependencies(check-go lint speccheck staticcheck)

# 快速门禁：gofmt + go vet + archcheck + versioncheck + routecheck；staticcheck 较慢，放入夜间/手动全量
add_custom_target(check-go-fast)
add_dependencies(check-go-fast lint speccheck)

add_custom_target(check-web)
add_dependencies(check-web web-lint web-typecheck test-extension extension-package)

add_custom_target(test-security)
add_dependencies(test-security govulncheck go-licenses web-audit web-licenses)
