# 容器镜像构建、通知、Playwright/性能/模糊/混沌等外围目标（编译仍由 CMake 调度）。
# 不再打包二进制/离线包；Release 只发布 docker-compose.yaml，本体镜像由 release.yml 构建推送 GHCR。
set(ZEOKEEL_DIST_DIR "${CMAKE_SOURCE_DIR}/dist" CACHE PATH "发布包输出目录")
set(ZEOKEEL_IMAGE "zeokeel:${ZEOKEEL_VERSION}" CACHE STRING "容器镜像标签")
set(ZEOKEEL_PLAYWRIGHT_DIR "${CMAKE_SOURCE_DIR}/test/e2e/playwright" CACHE PATH "Playwright 目录")
set(ZEOKEEL_FUZZTIME "10m" CACHE STRING "fuzz 时长")
set(ZEOKEEL_PERF_SCRIPT "${CMAKE_SOURCE_DIR}/test/perf/run.sh" CACHE FILEPATH "性能测试脚本")
set(ZEOKEEL_PERF_MANIFEST "$ENV{MANIFEST}" CACHE STRING "性能造数清单输出路径（夜间 perf 使用）")
# 造数规模：默认第 1.5 节（50 个应用、5000 用户、每应用 20000 条）；夜间 CI 在托管 runner 上用缩小档（ADR-483）。
set(ZEOKEEL_PERF_APPS "50" CACHE STRING "性能造数应用数")
set(ZEOKEEL_PERF_USERS "5000" CACHE STRING "性能造数用户数")
set(ZEOKEEL_PERF_ROWS "20000" CACHE STRING "性能造数每个应用的记录数")

add_custom_target(notices
  COMMAND "${CMAKE_COMMAND}" -E make_directory "${ZEOKEEL_DIST_DIR}"
  COMMAND "${GO_EXECUTABLE}" run ./tools/notices -o "${ZEOKEEL_DIST_DIR}/THIRD_PARTY_NOTICES"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)
add_dependencies(notices web-install)

add_custom_target(image
  COMMAND "${BASH_EXECUTABLE}" -c
    "test -f '${CMAKE_SOURCE_DIR}/sandbox-img/sandbox.img' || { echo '缺少 sandbox-img/sandbox.img：先运行 sudo deploy/rootfs/build-rootfs.sh --format img --out sandbox-img/sandbox.img'; exit 1; }"
  COMMAND "${BASH_EXECUTABLE}" -c
    "test -f '${CMAKE_SOURCE_DIR}/connectors/connectors.tar' || deploy/connectors/build-connectors.sh --arch amd64 --out '${CMAKE_SOURCE_DIR}/connectors/connectors.tar'"
  COMMAND "${DOCKER_EXECUTABLE}" buildx build -f "${CMAKE_SOURCE_DIR}/deploy/Dockerfile" --load
    --build-context "sandbox-img=${CMAKE_SOURCE_DIR}/sandbox-img"
    --build-context "connectors=${CMAKE_SOURCE_DIR}/connectors"
    -t "${ZEOKEEL_IMAGE}"
    --build-arg "VERSION=${ZEOKEEL_VERSION}"
    --build-arg "COMMIT=${ZEOKEEL_COMMIT}"
    --build-arg "SOURCE_DATE_EPOCH=${ZEOKEEL_SOURCE_DATE_EPOCH}"
    "${CMAKE_SOURCE_DIR}"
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

# DSL 相关代码改动后上线前必须跑（ADR-513）：DSL 模糊目标与语义变异 / 增量差分测试各 ZEOKEEL_FUZZ_ROUNDS 轮。
set(ZEOKEEL_FUZZ_ROUNDS "1" CACHE STRING "DSL 模糊测试轮数（ADR-518）")
set(ZEOKEEL_DSL_FUZZTIME "3m" CACHE STRING "DSL 模糊测试每个目标每轮的时长")
add_custom_target(fuzz-dsl
  COMMAND sh test/fuzz/dsl.sh "${ZEOKEEL_FUZZ_ROUNDS}" "${ZEOKEEL_DSL_FUZZTIME}"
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
    -base http://127.0.0.1:8080 -origin http://localhost:8080 -apps "${ZEOKEEL_PERF_APPS}" -users "${ZEOKEEL_PERF_USERS}" -rows "${ZEOKEEL_PERF_ROWS}" -mcp
    -ratelimit-read 100000 -ratelimit-write 100000 -out "${ZEOKEEL_PERF_MANIFEST}"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)
