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
