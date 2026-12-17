# Go 编译目标：go-compile 与 web-build 并行，zeokeel（默认 ALL）等待两者完成后链接内嵌前端的二进制。

if(DEFINED ENV{VERSION} AND NOT "$ENV{VERSION}" STREQUAL "")
  set(_default_version "$ENV{VERSION}")
else()
  execute_process(COMMAND "${GIT_EXECUTABLE}" describe --tags --always --dirty
    WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}" ERROR_QUIET
    OUTPUT_VARIABLE _default_version OUTPUT_STRIP_TRAILING_WHITESPACE)
  if(_default_version STREQUAL "")
    set(_default_version "dev")
  endif()
endif()
set(ZEOKEEL_VERSION "${_default_version}" CACHE STRING "构建版本（-X main.version）")

if(DEFINED ENV{COMMIT} AND NOT "$ENV{COMMIT}" STREQUAL "")
  set(_default_commit "$ENV{COMMIT}")
else()
  execute_process(COMMAND "${GIT_EXECUTABLE}" rev-parse --short HEAD
    WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}" ERROR_QUIET
    OUTPUT_VARIABLE _default_commit OUTPUT_STRIP_TRAILING_WHITESPACE)
  if(_default_commit STREQUAL "")
    set(_default_commit "unknown")
  endif()
endif()
set(ZEOKEEL_COMMIT "${_default_commit}" CACHE STRING "构建提交（-X main.commit）")

if(DEFINED ENV{SOURCE_DATE_EPOCH} AND NOT "$ENV{SOURCE_DATE_EPOCH}" STREQUAL "")
  set(_default_epoch "$ENV{SOURCE_DATE_EPOCH}")
elseif(DEFINED ZEOKEEL_SOURCE_DATE_EPOCH AND NOT "${ZEOKEEL_SOURCE_DATE_EPOCH}" STREQUAL "")
  set(_default_epoch "${ZEOKEEL_SOURCE_DATE_EPOCH}")
else()
  execute_process(COMMAND "${GIT_EXECUTABLE}" log -1 --format=%ct
    WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}" ERROR_QUIET
    OUTPUT_VARIABLE _default_epoch OUTPUT_STRIP_TRAILING_WHITESPACE)
  if(_default_epoch STREQUAL "")
    set(_default_epoch "0")
  endif()
endif()
set(ZEOKEEL_SOURCE_DATE_EPOCH "${_default_epoch}" CACHE STRING "可复现构建时间戳（SOURCE_DATE_EPOCH）")
set(_build_time "1970-01-01T00:00:00Z")
execute_process(COMMAND date -u -d "@${ZEOKEEL_SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ
  ERROR_QUIET OUTPUT_VARIABLE _build_time OUTPUT_STRIP_TRAILING_WHITESPACE)
if(_build_time STREQUAL "")
  set(_build_time "1970-01-01T00:00:00Z")
endif()
set(ZEOKEEL_BUILD_TIME "${_build_time}")

set(ZEOKEEL_LDFLAGS
  "-s -w -X main.version=${ZEOKEEL_VERSION} -X main.commit=${ZEOKEEL_COMMIT} -X main.buildTime=${ZEOKEEL_BUILD_TIME}")

# 先编译全部 Go 包（与前端构建并行）；不产生最终二进制。
add_custom_target(go-compile
  COMMAND "${CMAKE_COMMAND}" -E env CGO_ENABLED=0
    "${GO_EXECUTABLE}" build -tags ne ./...
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

# 最终二进制依赖 web-build（内嵌 \`internal/web/dist\`），与 go-compile 并行完成后链接。
add_custom_target(zeokeel ALL
  COMMAND "${CMAKE_COMMAND}" -E make_directory "${ZEOKEEL_BIN_DIR}"
  COMMAND "${CMAKE_COMMAND}" -E env CGO_ENABLED=0
    "${GO_EXECUTABLE}" build -trimpath -tags ne
    -ldflags "${ZEOKEEL_LDFLAGS}"
    -o "${ZEOKEEL_BIN}" ./cmd/zeokeel
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)
add_dependencies(zeokeel go-compile web-build)

add_custom_target(build)
add_dependencies(build zeokeel)
