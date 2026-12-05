# ZeoKeel 回归报告 · 后半（2026-12-03）

范围：`packages/m* n* o* p* r* s* t* u* v* w*`、`third_party/...`、`internal/...`、`tools/...`，共 **166 个 Go 包**（不含 a–l，前半由另一代理负责）。

## 方法

```bash
export HOME=/data/zeokeel/.local/home GOTMPDIR=/root/.cache/zeokeel-tmp \
       TMPDIR=/root/.cache/zeokeel-tmp GOCACHE=/data/zeokeel/.gocache CGO_ENABLED=0
go test -tags purego -count=1 -p 1 -timeout 900s -json <166 个包>
```

串行（`-p 1`）、禁缓存（`-count=1`）、`-json` 逐事件解析，用于把每个 FAIL 归因到"本包测试失败"还是"上游包编译失败"（`Action:"build-output"` + `FailedBuild`）。

**注意：本工作区是多人/多代理并发现场**——回归期间 `git status` 98–142 项未提交改动，HEAD 从 `9b2b8ce8` 推进到 `8524bda5`，机器 4 核上负载 10–19（约 10 个代理同时跑 `go test`）。下表是**时间切片快照**，结论以"最终复核"一列为准。

## 结论

| 项 | 数 |
|---|---|
| 范围包 | 166 |
| **全绿（有测试且全过）** | **150** |
| 无测试文件（无法回归） | 16 |
| **失败包（复核后仍失败）** | **0** |
| 过程中曾失败、复核已恢复 | 30 |
| 过程中曾挂起（他人未提交用例，未决） | 1（`sdk/client`） |
| **我修的项** | **0**（无一处属包自身缺陷） |

累计测试用例：**6675 pass / 20 skip / 0 fail**（一次完整串行跑）。

## 失败清单（包 → 原因分类）

### A. 上游编译中断（他人在改，最终自行恢复）— 29 包 → 0
`internal/cliaccounttest, preset/agent-preset, preset/agent-preset-registry, schedule/schedule, schedule/tool-schedule, sdk/{client,protocol,server}, session/session-log-deepseek, session/session-title-first-prompt-llm, session/tool-session-control, settings/settings, shell/{shell-env,tool-bash,tool-pwsh}, subagent/*(8), team/{agent-team,tool-agent-team}, test-support/{llm-mock-server,m2-journey}, workflow/workflow-ptc`

- 首条失败断言原文：`packages/boot/app-boot/index.go:165:18: undefined: url`（`url` 未导入）
- 分类：**并发中间态**（a–l 范围的 `boot/app-boot` 正被他人编辑，当时不可编译）。不属于本包问题，未改动。
- 复核：21:24 串行重跑 29 包 → 28 通过；`session-title-first-prompt-llm` 又遇 `llm/llm-pi-ai` 中断（`pi_bedrock_credentials.go:243:10: undefined: awsLoginCredentials`，他人新文件 `pi_bedrock_login.go` 尚未落盘），21:24:55 再跑通过。

### B. 同包内抖动（他人在改的包，只记录不碰）— `packages/sdk/server`
- 首条失败断言原文：`plugin_apply_test.go:259: settlement calls = 0`；另一次为 `approval_specs_test.go:264: systemPrompt: failed (plugin failed: toolOrder must contain the "<unlisted-tools>" rest entry)`
- 分类：**测试竞态 / 包内全局状态串味**——`cordis.Root()` 全局单例 + 异步清理，`t.Parallel` 下用例互相污染；在他人**未提交**版本上 8 次跑失败 3 次。
- 处理：该包归 `sdk3` 代理所有，**未触碰**。owner 提交 `085b3b6d`（"sdk/server 与 acp 剩余 spec，4 处真缺陷"）后，我复压 **8/8 全过**。

### C. 挂起（他人正在写的新用例，未决）— `packages/sdk/client`
- 现象：22:06 起全量跑停在 `TestRunReportsCommandTimeoutWithoutCancelling`；单独 `-run` 复现，`-timeout 90s` 打出 goroutine dump（`sdk/protocol.LineTransport.readLoop` 等读）。
- 原文：测试 `run_test.go:821` 期望 `RequestTimeoutError`（per-call timeout），实际 `Run` 不返回；`run_test.go`、`api.go` 均为**未提交**改动（另有一代理已在 `/root/.cache/zeokeel-tmp/client-run1.log` 跟同一问题）。
- 分类：**并发中间态**（功能实现与用例同时在写）。该包不属我，只记录不碰；run2（21:12）时 `sdk/client` 6.79s 全过。

### D. 假失败：超时设置过紧 — `packages/ptc-runtime/ptc-runtime-node`
- 该包单次跑实测 **149s / 175s**；我在高负载下用 `-timeout 100s/120s` 复跑时它以 `panic: test timed out` 失败（挂点每次不同：`typeStripper.exchange` 读 node 助手回包、`policy_processes_test.go:143`），一度误判为死锁。
- 分类：**环境（机器过载）+ 我自设超时**，非缺陷。用 `-timeout 800s` 复跑通过（见文末实测）。

## 我改了什么

**无。** 31 处失败/挂起全部归因到"他人在改的上游包编译中断"、"他人正在改的包内测试竞态"、"他人正在写的新用例挂起"，按约定只记录不修；无一处是 m–w 范围内包自身的产品缺陷或需修复的断言。

## 余下未修 / 盲区与建议

1. **16 个包没有测试文件**，回归无法覆盖：`internal/{agenttest,cliaccounttest,deps,gatewaytest,nodeos,packaged,registry,testenv}`、`packages/session/session-persistence/persistencetest`、`subagent/{subagent-fork-in-process,subagent-spawn-in-process}`、`util/lazy-require`、`third_party/{element,group}`、`tools/{dshinv,dshrecord}`。
2. **20 个用例被跳过**（真实能力未验证）：`ssh/ssh` 的 `TestLiveSSHWorkspaceAcceptance`（无真 sshd）、`shell/pwsh-local|pwsh-sandbox|tool-pwsh-persistent`（本机无 pwsh）、`bash-sandbox`/`storage-sqlite` 的权限类（以 root 跑，EACCES 语义不成立）、`session-persistence-jsonl` 的 golden/lease 互操作、`session-persistence-sqlite` 撕裂尾、各 `subagent-*` 的 helper 进程入口。建议 CI 用非 root + 装 pwsh + `ZEOKEEL_REQUIRE_INTEROP=1`，把跳过变失败。
3. **进程模型**：`ptc-runtime-node` 单包 150–175s，且依赖真实 `node`；建议允许该包 `-timeout 600s` 以上，不要用短超时判死。回归时机器上并发代理过多（负载 19/4 核），任何超时类失败都应先排除资源争抢。
4. **并发工作区风险**：本次 31 处"失败/挂起"全部来自共用工作区里的在途编辑。若要可信的发布门禁，回归应跑在 `git worktree` 出来的干净 HEAD 快照上（如 `/tmp/zk-head`），而不是活跃工作区，否则任何时刻的快照都掺着别人半成品的编译中断。我在 22:02 起的第三次全量确认跑就因 `sdk/client` 的在途改动挂起而中止（`run2` + 定向复核仍有效）。

## 附：实测证据

- 完整串行跑 #2（21:12→21:21，`-timeout 900s`）：149 绿 + 1 上游阻断 + 16 无测试；用例级 6675 pass / 20 skip / 0 fail。
- 21:24 重跑曾失败的 30 包：29 通过，1 因 `llm/llm-pi-ai` 中断；21:24:55 该包再跑通过。
- 21:35 `sdk/server` owner 提交后复压 8 次全过。
- `ptc-runtime-node`：run#1 149.087s、run#2 175.176s、定向复跑 132.776s，三次全过；短超时（100s/120s）复跑出现的 `test timed out` 属自设阈值 + 机器过载，非死锁。