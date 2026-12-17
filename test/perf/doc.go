// Package perf 是性能测试（规格第 1.5 节非功能目标、第 17.1 节 "性能测试：k6，每个里程碑运行，结果入库对比"、
// 第 17.4 节夜间流水线、第 18 章 M4 验收 "5000 用户、50 个应用的压测达标"）。
//
//   - datagen/：数据生成器（Go），经 HTTP 能力在真实部署中创建用户、用户组、应用、压测 DSL 与记录，输出清单；
//   - k6/：k6 脚本（k6 是外部工具，不进依赖）：read（get / query 延迟与读取吞吐）、write（create / update 延迟与写入吞吐）、
//     mcp（tools/list、tools/call）、concurrent（500 并发在线、轮转 5000 用户）、snapshot（50 个应用的快照加载与发布生效延迟）；
//     k6/smoke/ 是在 node 中执行脚本的桩运行时（TestK6ScriptsSmoke）；
//   - loadgen/：没有 k6 时的 Go 压测驱动（标准库实现），同一份清单、请求、标签与阈值，输出与 k6 摘要同结构的 JSON（ADR-099）；
//   - perfresult/：把 k6 结果写入结果库并与基线对比（回退超过容差或阈值不达标时退出码非零）；
//   - init.sh：按 zeokeel.yaml 模板初始化本机 PostgreSQL 19、随机密码/KEK、zeokeel_admin 与 zeokeel init（复用 deploy/compose/initdb）；
//   - run.sh：依次运行全部场景并入库对比；startup.sh：测量启动到 /readyz 就绪的时间（≤ 10 秒，50 个应用）；
//     两者通过 test/lib/common.sh 共用 GO、repo_root 与 wait_ready（/readyz 轮询）。
package perf
