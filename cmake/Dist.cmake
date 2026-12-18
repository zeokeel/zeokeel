# 发布包、通知、Playwright/性能/模糊/混沌等外围目标（编译仍由 CMake 调度）。
set(ZEOKEEL_DIST_DIR "${CMAKE_SOURCE_DIR}/dist" CACHE PATH "发布包输出目录")
set(ZEOKEEL_DIST_ARCHS "amd64" CACHE STRING "发布包目标架构（v1.0.0 发布只构建 amd64；可按需覆盖）")
set(ZEOKEEL_IMAGE "zeokeel:${ZEOKEEL_VERSION}" CACHE STRING "容器镜像标签")
set(ZEOKEEL_IMAGE_PLATFORMS "linux/amd64" CACHE STRING "OCI 镜像平台（v1.0.0 发布只构建 linux/amd64）")
set(ZEOKEEL_PLAYWRIGHT_DIR "${CMAKE_SOURCE_DIR}/test/e2e/playwright" CACHE PATH "Playwright 目录")
set(ZEOKEEL_FUZZTIME "10m" CACHE STRING "fuzz 时长")
set(ZEOKEEL_PERF_SCRIPT "${CMAKE_SOURCE_DIR}/test/perf/run.sh" CACHE FILEPATH "性能测试脚本")
set(ZEOKEEL_PERF_MANIFEST "$ENV{MANIFEST}" CACHE STRING "性能造数清单输出路径（夜间 perf 使用）")

add_custom_target(notices
  COMMAND "${CMAKE_COMMAND}" -E make_directory "${ZEOKEEL_DIST_DIR}"
  COMMAND "${GO_EXECUTABLE}" run ./tools/notices -o "${ZEOKEEL_DIST_DIR}/THIRD_PARTY_NOTICES"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)
add_dependencies(notices web-install)

add_custom_target(deploy-sync
  COMMAND "${CMAKE_COMMAND}" -E copy_if_different
    "${CMAKE_SOURCE_DIR}/deploy/prometheus/zeokeel-alerts.yaml"
    "${CMAKE_SOURCE_DIR}/deploy/helm/zeokeel/files/zeokeel-alerts.yaml"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  VERBATIM)

foreach(_arch IN LISTS ZEOKEEL_DIST_ARCHS)
  string(REPLACE ";" " " _arch_display "${_arch}")
  set(_tag "zeokeel_${ZEOKEEL_VERSION}_linux_${_arch}")
  set(_d "${ZEOKEEL_DIST_DIR}/${_tag}")
  add_custom_target(dist-${_arch}
    COMMAND "${CMAKE_COMMAND}" -E rm -rf "${_d}"
    COMMAND "${CMAKE_COMMAND}" -E make_directory "${_d}/bin" "${_d}/dict" "${_d}/deploy"
    COMMAND "${CMAKE_COMMAND}" -E env CGO_ENABLED=0 GOOS=linux GOARCH=${_arch}
      "${GO_EXECUTABLE}" build -trimpath -buildvcs=true -tags ne
      -ldflags "-s -w -buildid= -X main.version=${ZEOKEEL_VERSION} -X main.commit=${ZEOKEEL_COMMIT} -X main.buildTime=${ZEOKEEL_BUILD_TIME}"
      -o "${_d}/bin/zeokeel" ./cmd/zeokeel
    COMMAND "${CMAKE_COMMAND}" -E copy "${CMAKE_SOURCE_DIR}/dict/dict.txt" "${CMAKE_SOURCE_DIR}/dict/LICENSE" "${_d}/dict/"
    COMMAND "${CMAKE_COMMAND}" -E copy "${CMAKE_SOURCE_DIR}/LICENSE" "${ZEOKEEL_DIST_DIR}/THIRD_PARTY_NOTICES" "${_d}/"
    COMMAND "${CMAKE_COMMAND}" -E copy_directory "${CMAKE_SOURCE_DIR}/deploy/config" "${_d}/deploy/config"
    COMMAND "${CMAKE_COMMAND}" -E copy_directory "${CMAKE_SOURCE_DIR}/deploy/systemd" "${_d}/deploy/systemd"
    COMMAND "${CMAKE_COMMAND}" -E copy_directory "${CMAKE_SOURCE_DIR}/deploy/prometheus" "${_d}/deploy/prometheus"
    COMMAND "${BASH_EXECUTABLE}" "${CMAKE_SOURCE_DIR}/cmake/pack-dist.sh"
      "${ZEOKEEL_DIST_DIR}" "${_tag}" "${ZEOKEEL_SOURCE_DATE_EPOCH}"
    WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
    USES_TERMINAL
    VERBATIM)
  add_dependencies(dist-${_arch} web-build notices)
endforeach()

set(_dist_targets)
foreach(_arch IN LISTS ZEOKEEL_DIST_ARCHS)
  list(APPEND _dist_targets dist-${_arch})
endforeach()
add_custom_target(dist-checksums
  COMMAND "${BASH_EXECUTABLE}" -c
    "cd '${ZEOKEEL_DIST_DIR}' && sha256sum *.tar.gz > SHA256SUMS"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)
add_dependencies(dist-checksums ${_dist_targets})
add_custom_target(dist)
add_dependencies(dist dist-checksums)

add_custom_target(image
  COMMAND "${DOCKER_EXECUTABLE}" buildx build -f "${CMAKE_SOURCE_DIR}/deploy/Dockerfile" --load
    -t "${ZEOKEEL_IMAGE}"
    --build-arg "VERSION=${ZEOKEEL_VERSION}"
    --build-arg "COMMIT=${ZEOKEEL_COMMIT}"
    --build-arg "SOURCE_DATE_EPOCH=${ZEOKEEL_SOURCE_DATE_EPOCH}"
    "${CMAKE_SOURCE_DIR}"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(image-oci
  COMMAND "${CMAKE_COMMAND}" -E make_directory "${ZEOKEEL_DIST_DIR}"
  COMMAND "${DOCKER_EXECUTABLE}" buildx build -f deploy/Dockerfile
    --platform "${ZEOKEEL_IMAGE_PLATFORMS}"
    --build-arg "VERSION=${ZEOKEEL_VERSION}"
    --build-arg "COMMIT=${ZEOKEEL_COMMIT}"
    --build-arg "SOURCE_DATE_EPOCH=${ZEOKEEL_SOURCE_DATE_EPOCH}"
    --output "type=oci,dest=${ZEOKEEL_DIST_DIR}/zeokeel-image.oci.tar,rewrite-timestamp=true"
    .
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(playwright-install
  COMMAND "${PNPM_EXECUTABLE}" install --frozen-lockfile
  COMMAND "${PNPM_EXECUTABLE}" exec playwright install --with-deps chromium
  WORKING_DIRECTORY "${ZEOKEEL_PLAYWRIGHT_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(test-playwright
  COMMAND "${PNPM_EXECUTABLE}" exec playwright test
  WORKING_DIRECTORY "${ZEOKEEL_PLAYWRIGHT_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(fuzz
  COMMAND "${CMAKE_COMMAND}" -E env "FUZZTIME=${ZEOKEEL_FUZZTIME}" sh test/fuzz/run.sh
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(chaos
  COMMAND "${GO_EXECUTABLE}" test -tags "ne chaos" -count=1 -timeout 30m ./test/chaos/
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(perf
  COMMAND sh "${ZEOKEEL_PERF_SCRIPT}"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(perf-datagen
  COMMAND "${GO_EXECUTABLE}" run ./test/perf/datagen
    -base http://127.0.0.1:8080 -origin http://localhost:8080 -apps 50 -users 5000 -rows 20000 -mcp
    -ratelimit-read 100000 -ratelimit-write 100000 -out "${ZEOKEEL_PERF_MANIFEST}"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)
