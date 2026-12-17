// Package sandbox（第 5 层设施）实现用户隔离运行时（沙箱）的核心执行与限额（规格第 20.2、20.3.11、20.3.12、16.7、20.11 节）。
//
// 运行时由三部分组成：
//   - 纯逻辑：RuntimeConfig / 路径布局（20.2.2）/ uid 池 / 执行请求校验 / 输出 head+tail 采集（20.3.12）/
//     cgroup v2 限额文件（20.2.2）/ 出网代理纯逻辑（20.2.6）/ zeokeel-call 桥（20.3.11）；
//   - 父进程侧：准备会话目录与属主、cgroup、proc/sysfs 可见性挂载点，re-exec 自身 init 进程，
//     通过管道采集输出、按超时/取消杀进程组并清理全部资源；
//   - init 子进程（重新执行同一二进制的隐藏模式）：user/mount/pid/uts/ipc/net 命名空间、uid/gid 映射、
//     overlay lower+upper、workspace bind、pivot_root、伪文件系统收紧、NoNewPrivs+清空能力后 exec 用户命令。
//
// 依赖：golang.org/x/sys/unix（v0.51.0，BSD-3-Clause）。按规格第 20.2.1 与第 2 章（ADR-148）要求，
// go.mod 中应将其由 indirect 登记为直接依赖，并在第 2 章依赖表登记版本与许可证。
//
// 本包不直接访问数据库：host_uid/host_gid 由调用方（平台层）从 platform.user_runtime 传入，
// 本包提供 UIDPool 纯内存分配器与校验函数供调用方使用或测试。
package sandbox
