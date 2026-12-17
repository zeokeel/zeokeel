# 前端依赖安装（stamp 缓存）与前端构建/检查/测试目标。
file(GLOB WEB_PACKAGE_FILES CONFIGURE_DEPENDS
  "${WEB_DIR}/package.json"
  "${WEB_DIR}/pnpm-lock.yaml"
  "${WEB_DIR}/pnpm-workspace.yaml"
  "${WEB_DIR}/apps/*/package.json"
  "${WEB_DIR}/packages/*/package.json"
  "${WEB_DIR}/scripts/*/package.json")

set(WEB_INSTALL_STAMP "${CMAKE_BINARY_DIR}/web-install.stamp")
add_custom_command(
  OUTPUT "${WEB_INSTALL_STAMP}"
  COMMAND "${PNPM_EXECUTABLE}" install --frozen-lockfile
  COMMAND "${CMAKE_COMMAND}" -E touch "${WEB_INSTALL_STAMP}"
  WORKING_DIRECTORY "${WEB_DIR}"
  DEPENDS ${WEB_PACKAGE_FILES}
  COMMENT "安装前端依赖（pnpm install --frozen-lockfile）"
  VERBATIM)
add_custom_target(web-install DEPENDS "${WEB_INSTALL_STAMP}")

file(GLOB_RECURSE WEB_SOURCES CONFIGURE_DEPENDS
  "${WEB_DIR}/apps/*"
  "${WEB_DIR}/packages/*"
  "${WEB_DIR}/scripts/*")
list(FILTER WEB_SOURCES INCLUDE REGEX "\\.(ts|tsx|js|jsx|mjs|cjs|css|html|json|yaml)$")
list(FILTER WEB_SOURCES EXCLUDE REGEX "/(node_modules|\\.turbo|dist|coverage)/")
list(APPEND WEB_SOURCES
  "${WEB_DIR}/package.json"
  "${WEB_DIR}/pnpm-lock.yaml"
  "${WEB_DIR}/pnpm-workspace.yaml"
  "${WEB_DIR}/turbo.json"
  "${WEB_DIR}/tsconfig.base.json"
  "${WEB_DIR}/biome.json"
  "${ZEOKEEL_BRAND_WEB_OUT}")

set(WEB_BUILD_STAMP "${CMAKE_BINARY_DIR}/web-build.stamp")
add_custom_command(
  OUTPUT "${WEB_BUILD_STAMP}"
  COMMAND "${CMAKE_COMMAND}" -E env
    "ZEOKEEL_BRAND_DIR=${ZEOKEEL_BRAND_DIR}"
    "ZEOKEEL_BRAND_ASSETS_DIR=${ZEOKEEL_BRAND_ASSETS_DIR}"
    "${PNPM_EXECUTABLE}" exec turbo run build
    --filter=@zeokeel/console... --filter=@zeokeel/mobile...
  COMMAND "${CMAKE_COMMAND}" -P "${CMAKE_SOURCE_DIR}/cmake/CheckWebDist.cmake"
  COMMAND "${CMAKE_COMMAND}" -E touch "${WEB_BUILD_STAMP}"
  WORKING_DIRECTORY "${WEB_DIR}"
  DEPENDS "${WEB_INSTALL_STAMP}" ${WEB_SOURCES} "${CMAKE_SOURCE_DIR}/cmake/CheckWebDist.cmake"
  BYPRODUCTS "${CMAKE_SOURCE_DIR}/internal/web/mcpapp/mcpapp.js"
  COMMENT "构建前端（turbo：桌面端 + 移动端）"
  VERBATIM)
add_custom_target(web-build DEPENDS "${WEB_BUILD_STAMP}")

# 工作目录/web 下运行 pnpm 脚本（turbo 会并行调度各 workspace 包）。
function(add_web_pnpm_target name script)
  add_custom_target(${name}
    COMMAND "${CMAKE_COMMAND}" -E env
      "ZEOKEEL_BRAND_DIR=${ZEOKEEL_BRAND_DIR}"
      "ZEOKEEL_BRAND_ASSETS_DIR=${ZEOKEEL_BRAND_ASSETS_DIR}"
      "${PNPM_EXECUTABLE}" run ${script}
    WORKING_DIRECTORY "${WEB_DIR}"
    USES_TERMINAL
    VERBATIM)
  add_dependencies(${name} web-install)
endfunction()

add_web_pnpm_target(web-lint lint)
add_web_pnpm_target(web-typecheck typecheck)
add_web_pnpm_target(test-web test)
add_web_pnpm_target(test-web-pr test:pr)
add_web_pnpm_target(web-licenses check-licenses)

add_custom_target(web-audit
  COMMAND "${PNPM_EXECUTABLE}" audit --audit-level high
  WORKING_DIRECTORY "${WEB_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(webcheck
  COMMAND "${CMAKE_COMMAND}" -P "${CMAKE_SOURCE_DIR}/cmake/CheckWebDist.cmake"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)
