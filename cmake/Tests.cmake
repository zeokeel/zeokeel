# Go 测试分片：按各包测试文件数从大到小轮转分片，CMake -j / CI 矩阵并行执行。
# ZEOKEEL_GO_TEST_PLAN=OFF 时不在配置阶段运行 go list ./...（不需要跑 Go 测试的 CI job 使用，避免配置阶段下载模块）。
option(ZEOKEEL_GO_TEST_PLAN "配置阶段生成 Go 测试分片计划（会运行 go list ./...）" ON)
option(ZEOKEEL_GO_TEST_EXCLUDE_E2E "Go 测试分片排除 ./test/e2e（由独立 test-e2e 分片任务运行）" OFF)
# 大包按顶层用例拆成多份（test/gosplit/gosplit.sh），每份作为独立单元参与分片并排在最前，避免单包成为长尾。
# 格式：<包路径后缀>=<份数>；份数按本地完整测试耗时定（2026-12-18：platform 366s、cmd/zeokeel 266s、adapt 210s、schema/exec 175s）。
set(ZEOKEEL_TEST_SPLIT "internal/platform=6;cmd/zeokeel=4;cmd/zeokeel/internal/adapt=3;internal/schema/exec=2"
  CACHE STRING "按用例拆分的大测试包：<包路径后缀>=<份数>，分号分隔")

set(_go_test_flags -tags ne -count=1 -timeout 60m -p 1)
if(ZEOKEEL_TEST_RACE)
  list(APPEND _go_test_flags -race)
endif()

if(ZEOKEEL_GO_TEST_PLAN)
  execute_process(
    COMMAND "${GO_EXECUTABLE}" list -tags ne
      -f "{{.ImportPath}}\t{{len .TestGoFiles}}\t{{len .XTestGoFiles}}" ./...
    WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
    OUTPUT_VARIABLE _go_pkg_out
    ERROR_VARIABLE _go_pkg_err
    RESULT_VARIABLE _go_pkg_rc)
  if(NOT _go_pkg_rc EQUAL 0)
    message(FATAL_ERROR "go list ./... 失败（退出码 ${_go_pkg_rc}）：\n${_go_pkg_err}")
  endif()

  string(REPLACE "\n" ";" _go_pkg_lines "${_go_pkg_out}")
  set(_weighted)
  set(_split_units)
  set(_split_pkgs)
  foreach(_line IN LISTS _go_pkg_lines)
    string(STRIP "${_line}" _line)
    if(_line STREQUAL "")
      continue()
    endif()
    string(REPLACE "\t" ";" _parts "${_line}")
    list(LENGTH _parts _n)
    if(_n LESS 3)
      continue()
    endif()
    list(GET _parts 0 _pkg)
    if(ZEOKEEL_GO_TEST_EXCLUDE_E2E AND _pkg MATCHES "/test/e2e$")
      continue()
    endif()
    list(GET _parts 1 _tf)
    list(GET _parts 2 _xtf)
    math(EXPR _w "${_tf}+${_xtf}")
    if(_w EQUAL 0)
      continue()
    endif()
    set(_split_n 0)
    foreach(_spec IN LISTS ZEOKEEL_TEST_SPLIT)
      if(_spec MATCHES "^(.+)=([0-9]+)$")
        set(_suffix "${CMAKE_MATCH_1}")
        set(_parts_n "${CMAKE_MATCH_2}")
        string(LENGTH "${_pkg}" _pl)
        string(LENGTH "/${_suffix}" _sl)
        if(_pl GREATER_EQUAL _sl)
          math(EXPR _off "${_pl}-${_sl}")
          string(SUBSTRING "${_pkg}" ${_off} -1 _tail)
          if(_tail STREQUAL "/${_suffix}")
            set(_split_n ${_parts_n})
          endif()
        endif()
      elseif(NOT _spec STREQUAL "")
        message(FATAL_ERROR "ZEOKEEL_TEST_SPLIT 项格式应为 <包路径后缀>=<份数>：${_spec}")
      endif()
    endforeach()
    if(_split_n GREATER 1)
      math(EXPR _last_part "${_split_n}-1")
      foreach(_k RANGE ${_last_part})
        list(APPEND _split_units "${_pkg}|${_split_n}|${_k}")
      endforeach()
      list(APPEND _split_pkgs "${_pkg}") # test-fast 仍按整包运行
      continue()
    endif()
    set(_pad "0000${_w}")
    string(LENGTH "${_pad}" _len)
    math(EXPR _start "${_len}-4")
    string(SUBSTRING "${_pad}" ${_start} 4 _key)
    list(APPEND _weighted "${_key} ${_pkg}")
  endforeach()
  list(SORT _weighted ORDER DESCENDING)

  if(ZEOKEEL_TEST_SHARDS LESS 1)
    set(ZEOKEEL_TEST_SHARDS 1)
  endif()
  math(EXPR _last_shard "${ZEOKEEL_TEST_SHARDS}-1")
  foreach(_i RANGE ${_last_shard})
    set(_shard_${_i})
  endforeach()
  foreach(_i RANGE ${_last_shard})
    set(_shard_cmds_${_i})
  endforeach()
  # 先轮转拆分单元（最重），再接着轮转普通包。
  set(_idx 0)
  foreach(_unit IN LISTS _split_units)
    string(REPLACE "|" ";" _u "${_unit}")
    list(GET _u 0 _upkg)
    list(GET _u 1 _un)
    list(GET _u 2 _uk)
    math(EXPR _slot "${_idx} % ${ZEOKEEL_TEST_SHARDS}")
    list(APPEND _shard_cmds_${_slot}
      COMMAND "${CMAKE_COMMAND}" -E env "GO=${GO_EXECUTABLE}"
        sh test/gosplit/gosplit.sh "${_upkg}" ${_un} ${_uk} ${_go_test_flags})
    math(EXPR _idx "${_idx}+1")
  endforeach()
  foreach(_entry IN LISTS _weighted)
    string(REGEX REPLACE "^[0-9]+ " "" _pkg "${_entry}")
    math(EXPR _slot "${_idx} % ${ZEOKEEL_TEST_SHARDS}")
    list(APPEND _shard_${_slot} "${_pkg}")
    math(EXPR _idx "${_idx}+1")
  endforeach()

  foreach(_i RANGE ${_last_shard})
    set(_cmds ${_shard_cmds_${_i}})
    if(_shard_${_i})
      list(APPEND _cmds COMMAND "${GO_EXECUTABLE}" test ${_go_test_flags} ${_shard_${_i}})
    endif()
    if(_cmds)
      add_custom_target(test-go-shard-${_i}
        ${_cmds}
        WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
        USES_TERMINAL
        VERBATIM)
    else()
      add_custom_target(test-go-shard-${_i}
        COMMAND "${CMAKE_COMMAND}" -E echo "分片 ${_i} 没有可运行的测试包")
    endif()
  endforeach()

  add_custom_target(test-go)
  if(ZEOKEEL_TEST_SHARD MATCHES "^[0-9]+$")
    math(EXPR _sel_shard "${ZEOKEEL_TEST_SHARD}")
    if(_sel_shard LESS 0 OR _sel_shard GREATER _last_shard)
      message(FATAL_ERROR "ZEOKEEL_TEST_SHARD=${ZEOKEEL_TEST_SHARD} 超出 0..${_last_shard}")
    endif()
    add_dependencies(test-go test-go-shard-${_sel_shard})
  else()
    foreach(_i RANGE ${_last_shard})
      add_dependencies(test-go test-go-shard-${_i})
    endforeach()
  endif()

  set(_fast_pkgs ${_split_pkgs})
  foreach(_entry IN LISTS _weighted)
    string(REGEX REPLACE "^[0-9]+ " "" _pkg "${_entry}")
    if(NOT _pkg MATCHES "/test/e2e$")
      list(APPEND _fast_pkgs "${_pkg}")
    endif()
  endforeach()
  add_custom_target(test-fast
    COMMAND "${GO_EXECUTABLE}" test -tags ne -count=1 -timeout 30m ${_fast_pkgs}
    WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
    USES_TERMINAL
    VERBATIM)
else()
  # 未生成测试分片计划：仅提供普通全量目标，供不需要分片的场景使用。
  add_custom_target(test-go
    COMMAND "${GO_EXECUTABLE}" test ${_go_test_flags} ./...
    WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
    USES_TERMINAL
    VERBATIM)
  add_custom_target(test-fast
    COMMAND "${GO_EXECUTABLE}" test -tags ne -count=1 -timeout 30m ./...
    WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
    USES_TERMINAL
    VERBATIM)
endif()

add_custom_target(test-short
  COMMAND "${GO_EXECUTABLE}" test -tags ne -short -count=1 ./...
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(test-core
  COMMAND "${CMAKE_COMMAND}" -E env "GO=${GO_EXECUTABLE}"
    sh test/core.sh
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

set(ZEOKEEL_E2E_SHARDS "3" CACHE STRING "Go 端到端测试分片数")
add_custom_target(test-e2e
  COMMAND "${CMAKE_COMMAND}" -E env "GO=${GO_EXECUTABLE}"
    sh test/e2e/shard.sh ${ZEOKEEL_E2E_SHARDS}
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(test-e2e-v2-stability
  COMMAND "${GO_EXECUTABLE}" test -tags ne -count=10 -timeout 540m ./test/e2e/ -run TestV2E2E
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(test-assistant-eval
  COMMAND "${GO_EXECUTABLE}" test -tags ne -count=1 -run Eval ./internal/assistant
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

add_custom_target(test-sandbox-root
  COMMAND "${CMAKE_COMMAND}" -E env "GO=${GO_EXECUTABLE}"
    bash test/sandbox-root.sh
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

# 容器内真实沙箱集成（ADR-461）：安全选项取自 deploy/compose/docker-compose.yaml；需要 docker 与本地镜像（IMAGE，默认 zeokeel:dev）。
add_custom_target(test-sandbox-container
  COMMAND "${CMAKE_COMMAND}" -E env "GO=${GO_EXECUTABLE}"
    bash test/sandbox-container.sh
  WORKING_DIRECTORY "${CMAKE_SOURCE_DIR}"
  USES_TERMINAL
  VERBATIM)

# 全量测试：Go 分片 + 前端测试 + 扩展测试相互独立，`cmake --build build -j --target test` 会并发执行。
add_custom_target(test)
add_dependencies(test test-go test-web test-extension)
add_custom_target(test-dev)
add_dependencies(test-dev test-short test-web test-e2e)
