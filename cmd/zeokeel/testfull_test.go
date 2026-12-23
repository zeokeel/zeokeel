package main

import "os"

// fullTests 报告是否运行耗时测试的全量版本（ZK_TEST_FULL=1，只在 CI 夜间定时任务中设置，规格第 17.4 节、ADR-522）。
// 推送、PR、发布与本机默认运行抽样版本：用例库与模板仍然全部检查，只减少每个种子的修改组数与改名目标。
func fullTests() bool { return os.Getenv("ZK_TEST_FULL") == "1" }
