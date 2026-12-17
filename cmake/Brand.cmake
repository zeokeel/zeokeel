# 品牌生成目标：配置阶段已生成；显式目标用于手动重新生成，也便于 CMake 构建图追踪。
add_custom_target(brand-gen
  COMMAND "${GO_EXECUTABLE}" run ./tools/brandgen
    -brands-dir "${ZEOKEEL_BRANDS_DIR}" -brand "${ZEOKEEL_BRAND}"
    -go-out "${ZEOKEEL_BRAND_GO_OUT}" -web-out "${ZEOKEEL_BRAND_WEB_OUT}"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(brand-assets
  COMMAND "${GO_EXECUTABLE}" run ./tools/brandassets
    -brand-dir "${ZEOKEEL_BRAND_DIR}" -out-dir "${ZEOKEEL_BRAND_ASSETS_DIR}"
  COMMAND "${CMAKE_COMMAND}" -E make_directory "${ZEOKEEL_EXTENSION_ICONS_DIR}"
  COMMAND "${CMAKE_COMMAND}" -E copy_directory
    "${ZEOKEEL_BRAND_ASSETS_DIR}/extension-icons" "${ZEOKEEL_EXTENSION_ICONS_DIR}"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(brand-apply
  COMMAND "${GO_EXECUTABLE}" run ./tools/brandapply
    -brand-dir "brands/${ZEOKEEL_BRAND}"
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)