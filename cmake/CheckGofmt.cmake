if(NOT DEFINED GOFMT_EXECUTABLE)
  message(FATAL_ERROR "CheckGofmt.cmake 需要 -DGOFMT_EXECUTABLE=gofmt")
endif()
get_filename_component(REPO_ROOT "${CMAKE_CURRENT_LIST_DIR}/.." ABSOLUTE)
execute_process(
  COMMAND "${GOFMT_EXECUTABLE}" -l cmd internal tools test
  WORKING_DIRECTORY "${REPO_ROOT}"
  OUTPUT_VARIABLE _out
  RESULT_VARIABLE _rc)
if(NOT _rc EQUAL 0)
  message(FATAL_ERROR "gofmt 执行失败（退出码 ${_rc}）")
endif()
if(NOT _out STREQUAL "")
  message(FATAL_ERROR "以下文件未 gofmt：\n${_out}")
endif()