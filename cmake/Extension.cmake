# 浏览器扩展：测试与打包目标（图标由 CMake 配置阶段的品牌派生写入 browser-extension/icons/）。
file(GLOB EXTENSION_TESTS CONFIGURE_DEPENDS "${CMAKE_SOURCE_DIR}/browser-extension/tests/*.test.cjs")

add_custom_target(test-extension
  COMMAND "${NODE_EXECUTABLE}" --test ${EXTENSION_TESTS}
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(extension-package
  COMMAND "${BASH_EXECUTABLE}" "${CMAKE_SOURCE_DIR}/browser-extension/scripts/package.sh"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(test-browser-extension)
add_dependencies(test-browser-extension test-extension)
add_custom_target(package-browser-extension)
add_dependencies(package-browser-extension extension-package)

# 企业统一部署的签名包（ADR-475）：用管理员提供的私钥打 CRX3，私钥不进仓库。
# 私钥路径：-DZEOKEEL_EXTENSION_KEY=<文件>，或构建时的环境变量 ZEOKEEL_BROWSER__EXTENSION_KEY_FILE（与平台配置同一变量）；
# 都没有时跳过并说明。-DZEOKEEL_EXTENSION_UPDATE_URL=https://<平台>/browser/ext/update.xml 时同时生成 update.xml。
set(ZEOKEEL_EXTENSION_KEY "" CACHE FILEPATH "浏览器插件签名私钥（PEM，不进仓库；为空时读环境变量）")
set(ZEOKEEL_EXTENSION_UPDATE_URL "" CACHE STRING "写入签名包的更新清单地址（可选）")
add_custom_target(extension-crx
  COMMAND "${GO_EXECUTABLE}" run ./tools/extcrx "-key=${ZEOKEEL_EXTENSION_KEY}" "-update-url=${ZEOKEEL_EXTENSION_UPDATE_URL}" -out browser-extension/dist
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)
