cmake_minimum_required(VERSION 3.24)
project(zeokeel LANGUAGES NONE)

# ZeoKeel 的统一构建/测试入口（规格第 17.4、17.5 节、ADR-449）。
# 本地与 CI 的所有编译、品牌生成、前端构建、测试、发布包都通过本文件驱动：
#   cmake -S . -B build [-DBRAND=official] [-DBRANDS_DIR=/path/to/brands] [-DZEOKEEL_TEST_SHARD=0]
#   cmake --build build -j
#   cmake --build build -j --target test
# 品牌源默认放在仓库根目录 brands/<brand>/（当前为普通目录，后续可把 BRANDS_DIR 指向独立私有仓库）。

list(APPEND CMAKE_MODULE_PATH "${CMAKE_CURRENT_SOURCE_DIR}/cmake")

set(ZEOKEEL_BRAND "official" CACHE STRING "选中的品牌目录名（brands/<BRAND>）")
set(ZEOKEEL_BRANDS_DIR "${CMAKE_CURRENT_SOURCE_DIR}/brands" CACHE PATH "品牌仓库根目录（可指向独立私有品牌仓库）")
set(ZEOKEEL_BIN_DIR "${CMAKE_CURRENT_SOURCE_DIR}/bin" CACHE PATH "二进制输出目录")
set(ZEOKEEL_TEST_SHARDS "4" CACHE STRING "Go 测试分片数")
set(ZEOKEEL_TEST_SHARD "all" CACHE STRING "本次运行的 Go 测试分片：all 或 0..N-1（CI 矩阵用）")
option(ZEOKEEL_TEST_RACE "Go 测试启用 -race" ON)

find_program(GO_EXECUTABLE go REQUIRED)
get_filename_component(_go_bin_dir "${GO_EXECUTABLE}" DIRECTORY)
find_program(GOFMT_EXECUTABLE gofmt HINTS "${_go_bin_dir}" REQUIRED)
find_program(NODE_EXECUTABLE node)
find_program(PNPM_EXECUTABLE pnpm)
if(NOT NODE_EXECUTABLE)
  set(NODE_EXECUTABLE node)
endif()
if(NOT PNPM_EXECUTABLE)
  set(PNPM_EXECUTABLE pnpm)
endif()
find_program(GIT_EXECUTABLE git REQUIRED)
find_program(BASH_EXECUTABLE bash REQUIRED)
find_program(DOCKER_EXECUTABLE docker)

set(ZEOKEEL_BRAND_DIR "${ZEOKEEL_BRANDS_DIR}/${ZEOKEEL_BRAND}")
set(ZEOKEEL_BRAND_GO_OUT "${CMAKE_CURRENT_SOURCE_DIR}/internal/brand/branddata.gen.go")
set(ZEOKEEL_BRAND_WEB_OUT "${CMAKE_CURRENT_SOURCE_DIR}/web/packages/brand/src/brand.gen.json")
set(ZEOKEEL_BRAND_ASSETS_DIR "${CMAKE_BINARY_DIR}/brand/${ZEOKEEL_BRAND}")
set(ZEOKEEL_EXTENSION_ICONS_DIR "${CMAKE_CURRENT_SOURCE_DIR}/browser-extension/icons")
set(ZEOKEEL_BIN "${ZEOKEEL_BIN_DIR}/zeokeel")
set(WEB_DIR "${CMAKE_CURRENT_SOURCE_DIR}/web")

foreach(f brand.json logo.svg logo-dark.svg)
  if(NOT EXISTS "${ZEOKEEL_BRAND_DIR}/${f}")
    message(FATAL_ERROR
      "找不到品牌源文件 ${ZEOKEEL_BRAND_DIR}/${f}。"
      "请确认第 ${ZEOKEEL_BRAND} 个品牌存在，或用 -DZEOKEEL_BRANDS_DIR=/path/to/brands 指定品牌仓库。")
  endif()
endforeach()

# 品牌生成：在配置阶段生成 Go/前端品牌数据与派生图形，保证随后 go list / pnpm 直接可用；
# 修改品牌源或生成器源码会触发 CMake 自动重新配置并重新生成。
set(ZEOKEEL_BRANDGEN_INPUTS
  "${ZEOKEEL_BRAND_DIR}/brand.json"
  "${CMAKE_CURRENT_SOURCE_DIR}/tools/brandgen/main.go")
set(_need_brandgen FALSE)
foreach(_out IN ITEMS "${ZEOKEEL_BRAND_GO_OUT}" "${ZEOKEEL_BRAND_WEB_OUT}")
  if(NOT EXISTS "${_out}")
    set(_need_brandgen TRUE)
  endif()
  foreach(_in IN LISTS ZEOKEEL_BRANDGEN_INPUTS)
    if(EXISTS "${_out}" AND "${_in}" IS_NEWER_THAN "${_out}")
      set(_need_brandgen TRUE)
    endif()
  endforeach()
endforeach()
if(_need_brandgen)
  execute_process(
    COMMAND "${GO_EXECUTABLE}" run ./tools/brandgen
      -brands-dir "${ZEOKEEL_BRANDS_DIR}" -brand "${ZEOKEEL_BRAND}"
      -go-out "${ZEOKEEL_BRAND_GO_OUT}" -web-out "${ZEOKEEL_BRAND_WEB_OUT}"
    WORKING_DIRECTORY "${CMAKE_CURRENT_SOURCE_DIR}"
    RESULT_VARIABLE _brandgen_rc)
  if(NOT _brandgen_rc EQUAL 0)
    message(FATAL_ERROR "tools/brandgen 生成品牌数据失败（退出码 ${_brandgen_rc}）")
  endif()
endif()

set(_brand_assets_stamp "${ZEOKEEL_BRAND_ASSETS_DIR}/.stamp")
set(ZEOKEEL_BRANDASSETS_INPUTS
  "${ZEOKEEL_BRAND_DIR}/logo.svg"
  "${ZEOKEEL_BRAND_DIR}/logo-dark.svg"
  "${CMAKE_CURRENT_SOURCE_DIR}/tools/brandassets/brandassets.go"
  "${CMAKE_CURRENT_SOURCE_DIR}/tools/brandassets/svgrender.go")
set(_need_brandassets FALSE)
if(NOT EXISTS "${_brand_assets_stamp}")
  set(_need_brandassets TRUE)
else()
  foreach(_in IN LISTS ZEOKEEL_BRANDASSETS_INPUTS)
    if("${_in}" IS_NEWER_THAN "${_brand_assets_stamp}")
      set(_need_brandassets TRUE)
    endif()
  endforeach()
endif()
if(_need_brandassets)
  execute_process(
    COMMAND "${GO_EXECUTABLE}" run ./tools/brandassets
      -brand-dir "${ZEOKEEL_BRAND_DIR}" -out-dir "${ZEOKEEL_BRAND_ASSETS_DIR}"
    WORKING_DIRECTORY "${CMAKE_CURRENT_SOURCE_DIR}"
    RESULT_VARIABLE _brandassets_rc)
  if(NOT _brandassets_rc EQUAL 0)
    message(FATAL_ERROR "tools/brandassets 派生品牌图形失败（退出码 ${_brandassets_rc}）")
  endif()
  file(MAKE_DIRECTORY "${ZEOKEEL_BRAND_ASSETS_DIR}")
  file(TOUCH "${_brand_assets_stamp}")
endif()
file(MAKE_DIRECTORY "${ZEOKEEL_EXTENSION_ICONS_DIR}")
file(COPY "${ZEOKEEL_BRAND_ASSETS_DIR}/extension-icons/" DESTINATION "${ZEOKEEL_EXTENSION_ICONS_DIR}")

set_property(DIRECTORY APPEND PROPERTY CMAKE_CONFIGURE_DEPENDS
  "${ZEOKEEL_BRAND_DIR}/brand.json"
  "${ZEOKEEL_BRAND_DIR}/logo.svg"
  "${ZEOKEEL_BRAND_DIR}/logo-dark.svg"
  "${CMAKE_CURRENT_SOURCE_DIR}/tools/brandgen/main.go"
  "${CMAKE_CURRENT_SOURCE_DIR}/tools/brandassets/brandassets.go"
  "${CMAKE_CURRENT_SOURCE_DIR}/tools/brandassets/svgrender.go")

include(Brand)
include(Web)
include(Extension)
include(Go)
include(Tests)
include(Checks)
include(Dist)
