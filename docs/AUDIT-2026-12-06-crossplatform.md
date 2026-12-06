# 跨平台语义审计（2026-12-06）

## 结论摘要

三处用户已报故障（Windows 目录私有判定、`Chmod` 当致命错误、"无托盘仍隐藏"）都已修复，但**同类问题在仓库里仍有 3 个 P0、6 个 P1、7 个 P2**；根因是 `packages/util/fsmode` 只被 2 个文件采用（5 个调用点），8 个 `os.Chmod` 调用点仍然直连，另外 Windows 上的硬链接、路径大小写身份和 `/tmp` 授权仍有语义空洞。

**P0 × 3 / P1 × 6 / P2 × 7**（合计 16 条）。

最严重的 3 处：
1. **`fsio.go` 原子写每次写文件都在 Windows 上 `Chmod(0o700)`，失败即整次写入失败** —— 这是唯一的"所有文件工具的公共写入路径"，影响面最大。
2. **`artifact.go` 用 `os.Chmod(outputPath, 0o700)` 的返回值收尾**（编译期就会让 Windows 构建的语义变成"若写成功则必失败"），把环境 SSH 的 artifact 构建变成 Windows 上要么假成功要么必然报错。
3. **`attachment-local` 每写一个对象就 `MakeReadOnly`（Windows = 只读属性）**，后续的对象/别名删除与覆盖在 Windows 上会 `ACCESS_DENIED` —— 一个"安全收敛"动作在 Windows 上变成了"永久不可改"。

---

## P0

### 1. 文件工具的公共原子写路径：Windows 上 `Chmod(0o700)` 失败即整次写入失败
- 位置：`packages/fs/fs-local/fsio.go:895`（同一函数还有 `:899` 的 `handle.Chmod(0o600)` 与 `:923` 的 `handle.Chmod(*mode)`）
- 代码：
```go
	if err := os.Mkdir(stagingDir, 0o700); err != nil {
		return fail(err)
	}
	stagingCreated = true
	if err := os.Chmod(stagingDir, 0o700); err != nil {   // :895
		return fail(err)
	}
	handle, err = os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		handle = nil
		return fail(err)
	}
	if err := handle.Chmod(0o600); err != nil {           // :899
		return fail(err)
	}
```
- Windows/macOS 上的实际后果：
  - 这个文件**已经正确识别了 Windows 的 DACL 特殊性**（`:907` 有 `if platform == "win32" && existingDestination { copyFileDacl(...) }`，`:866` 起还接了 `ReplaceFileWin32`），说明作者知道 Windows 分支存在。但紧挨着的 `os.Chmod` 却没有走 `fsmode`。
  - 因为 `Mkdir(stagingDir, 0o700)` 紧跟一次 `Chmod(stagingDir, 0o700)`，所以**每一次** `str_replace_editor` / `write` 的写入都会执行这条路径（不是只在"目标已存在"时才执行）。一旦 `os.Chmod` 在 Windows 上报错，`fail()` 会 `removeStagingDirOrThrow` 并返回 `FS_IO_ERROR`，**整个写入失败**。
  - macOS：APFS 上 `Chmod` 正常；但 `handle.Chmod(0o600)` 会把已经存在的老文件权限**收窄到 0600**，随后 `handle.Chmod(*mode)` 再恢复 —— 若中途失败，目标文件会被留在半收窄状态。macOS 上还有另一个衍生问题：`chmod` 在 SMB/NFS 网络盘（企业常见）上可能返回 `EPERM`，同样是整次写入失败。
- 与 DSH 原版的差异：DSH 的 `node:fs` `mkdir({mode})`/`chmod` 只在 POSIX 上表达权限；其 POSIX-only 校验一律用 `process.platform === 'win32'` 保护。这个 Go 移植点**有** platform 变量可用（`:850` 已读出 `internals.Platform`），却没有用它。
- 建议修法：
  ```go
  if err := fsmode.Restrict(stagingDir, 0o700); err != nil { return fail(err) }
  ...
  if !wroteWindows { if err := fsmode.Restrict(tempPath, 0o600); err != nil { return fail(err) } }
  ```
  注意 `handle.Chmod` 需要加平台判断（`fsmode` 只有 path 版），建议给 `fsmode` 补 `Fchmod(file *os.File, mode)`；`*mode` 恢复那一段（`:923`）在 Windows 上应整体跳过——Windows 的"模式"只表达只读位，用 `MakeReadOnly`/`ClearReadOnly` 表达意图更准确。

### 2. `artifact.go`：`os.WriteFile(...,0o700)` + `os.Chmod(...,0o700)` 双重 POSIX 语义，Windows 上必然报错或必然不留可执行性
- 位置：`packages/experimental/environment-ssh/artifact.go:187-190`
- 代码：
```go
	if err := os.WriteFile(outputPath, artifact, 0o700); err != nil {
		return err
	}
	return os.Chmod(outputPath, 0o700)
```
- Windows/macOS 上的实际后果：
  - 这是**整个函数的返回值**：只要 `WriteFile` 成功，`Chmod` 就是最后一次可能失败的调用。在 Windows 上 `os.Chmod(path, 0o700)` 去掉只读位（无害）；但**它是返回值**，任何 `ACCESS_DENIED`（文件被杀软/索引器/另一个进程短暂持有，或路径在受控目录）都会让"artifact 已经完好写出"变成"构建失败"。
  - 更要紧的是**语义错误**：`0o700` 在这条路径上的唯一作用是让 artifact **可执行**。Windows 的 `os.Chmod` 根本不表达执行位，所以即便成功也不产生"可执行"；真正的可执行性由扩展名（`.exe`/`.cmd`）决定。而 artifact 是 `.sh` stub + payload（`:14`、`:118` 的 `#!/bin/sh`），在 Windows 上本来就不可执行 —— 这意味着 Windows 上这条路径即使"成功"也是假的。
  - macOS：`0o700` 生效，但 `WriteFile` 已经把 mode 传给 `open(2)`，第二次 `Chmod` 是纯冗余；冗余的失败点即失败源。若在 umask `0o077` 下运行，`WriteFile` 得到 0700 也是对的，冗余仍在。
- 与 DSH 原版的差异：DSH 此处是 `writeFile(..., {mode: 0o700})`（Node 同样只在 POSIX 生效），**没有**后续的 `chmod`。Go 版多出来这一步纯属移植时加的保险，反而制造了失败点。
- 建议修法：删掉 `return os.Chmod(...)`，改为
  ```go
  if err := os.WriteFile(outputPath, artifact, 0o700); err != nil { return err }
  return fsmode.Restrict(outputPath, 0o700)   // 或直接 return nil
  ```
  并在 `BuildArtifactFromFile` 的文档里显式写"artifact 只在 POSIX 目标上可执行"。

### 3. `attachment-local`：对象发布后 `MakeReadOnly` 在 Windows 上变成只读属性，后续删除/覆盖 `ACCESS_DENIED`
- 位置：`packages/attachment/attachment-local/store.go:300`、`:435`（`fsmode.MakeReadOnly`），`fsmode.MakeReadOnly` 的 Windows 分支在 `packages/util/fsmode/fsmode.go:49-54`
- 代码：
```go
// fsmode.go:49
func MakeReadOnly(path string) error {
	if runtime.GOOS == "windows" {
		return os.Chmod(path, 0o444)
	}
	return os.Chmod(path, 0o400)
}
```
```go
// store.go:432-437（发布路径）
	if err := os.Remove(staged.path); err != nil {
		return err
	}
	if err := fsmode.MakeReadOnly(target); err != nil {
		return err
	}
```
- Windows/macOS 上的实际后果：
  - `0o444` 在 Windows 上**恰好**置位 `FILE_ATTRIBUTE_READONLY`。`fsmode.MakeReadOnly` 的注释说这是"the platform's own expression of the same intent"，对**单个文件**的"只被读"意图确实成立，但这里被用在**内容寻址存储的对象**上，而这些对象还要被后续操作触碰：
    - `store.go:461` 的 `os.Remove(path)`（对象 GC / 清理）、`:288-300` 的 `PublishImmutableAlias`（同一个对象挂第二个名字）、以及任何"重写已有对象"的路径。
    - Windows 上对 `FILE_ATTRIBUTE_READONLY` 文件 `DeleteFile` 会失败并返回 `ERROR_ACCESS_DENIED`（除非 `RemoveDirectory` 递归或显式清位）；`os.Remove` 不会自动清只读位。
  - 结果：Windows 上"删除一个已存储的附件"或"给同一对象再挂一个别名"会稳定失败（`ATTACHMENT_READ_FAILED` 之外的写失败路径），而 Linux 上同样的代码是正常的。这是**功能不可用**级别的差异，不是"少个权限位"。
  - macOS：`0o400` 语义正确，但同样会让 `os.Remove` 在**非 owner** 或某些网络卷上失败——macOS 的 POSIX 语义下 owner 可以 `unlink` 只读文件（取决于父目录写权限），所以 macOS 相对安全，风险集中在 Windows。
  - 另一个衍生后果：只读属性继承不到，但 `store.go:191` 的 `fsmode.Restrict(target, 0o700)` 让**目录**保留可写 —— 目录可写 + 文件只读，正是 Windows 上删不掉的那一类组合。
- 与 DSH 原版的差异：DSH 用 `chmod 0400` 是为了让**共享存储上的对象不可被改动**（`O_EXCL` + 只读是双保险）。在 Windows 上这条"双保险"就变成了"删不掉"，因此 DSH 的语义在 Windows 上无法照搬；应显式退化为"不加只读属性"（`O_EXCL` + SHA-256 校验已足够表达不可变）。
- 建议修法：
  ```go
  // 只在 POSIX 上收紧；Windows 用 O_EXCL + 摘要校验表达不可变
  func (o) freeze(path string) error {
      if runtime.GOOS == "windows" { return nil }
      return os.Chmod(path, 0o400)
  }
  ```
  并给 `os.Remove` 加"清只读再删"的 Windows 兜底（`ClearReadOnly` + `Remove`）。

---

## P1

### 1. `preset/agent-preset/skills.go`：`os.Chmod(name, 0o644)` 失败即放弃已写好的临时文件，Windows 上是无谓失败点
- 位置：`packages/preset/agent-preset/skills.go:215`
- 代码：
```go
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {   // :215
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, target); err != nil {
```
- Windows/macOS 上的实际后果：
  - `0o644` 在 Windows 上清掉临时文件的只读位（临时文件本来就不只读），调用成功与否**不承载任何意图**；但它是硬失败点：这一步失败就 `os.Remove(name)` 并返回错误，**用户得到的结论是"技能安装失败"**，而实际上文件内容完好。
  - Windows 特有触发条件：`os.CreateTemp` 建完文件后立即 `Chmod`，此时文件可能被 Defender/索引器短暂打开 → `ACCESS_DENIED`/`SHARING_VIOLATION`。这是 Windows 上相当常见的瞬时失败，Linux 上几乎不可能出现。
  - 注释里完全没有平台说明，也没有用 `fsmode`。
- 与 DSH 原版的差异：DSH 是 `chmod` 后 `rename`，POSIX 上 `chmod` 对临时文件是有效的（保证最终文件是 0644 而非 umask 决定的 0600）。在 Windows 上 DSH 的 `chmod({mode})` 同样无效——但 DSH 里这种失败不会发生（Node 的 `chmod` 在 Windows 上基本只返回成功或 EPERM，且没有文件占用窗口）。Go 版没有承袭"Windows 跳过"的保护。
- 建议修法：`if err := fsmode.Restrict(name, 0o644); err != nil { ... }`，即 Windows 上直接跳过。

### 2. `ptc-runtime-node/bootstrap.go`：同款 `os.Chmod(name, 0o644)` 失败即删文件
- 位置：`packages/ptc-runtime/ptc-runtime-node/bootstrap.go:101`
- 代码：
```go
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {   // :101
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
```
- Windows/macOS 上的实际后果：与上一条完全同构。额外影响：这是 PTC（programmatic tool calling）runtime 的 boot 路径，失败会让整个 PTC runtime 起不来，而错误信息指向 `chmod`，误导排障方向。
- 与 DSH 原版的差异：同 P1-1。
- 建议修法：同 P1-1（`fsmode.Restrict`）。

### 3. `cua/bridge.go`：这里**故意**忽略了 chmod 错误，但与相邻 `os.Rename` 的成败语义不一致
- 位置：`packages/experimental/cua/bridge.go:141`
- 代码：
```go
	_ = os.Chmod(name, 0o644)
	if err := os.Rename(name, path); err != nil {
```
- Windows/macOS 上的实际后果：
  - 这一处**不会**因 chmod 失败而失败（正确），但它暴露出同一仓库里三个 `writeAtomically` 变体（`skills.go`、`bootstrap.go`、`bridge.go`）对**同一个 chmod** 采取了三种不同策略：硬失败 / 硬失败 / 忽略。这不是漏改一处，而是"没有统一约定"。审计价值在于：它证明了"直接调 `os.Chmod` 的地方是可疑点"这一判断——三处里有两处是错的，而这处是"碰巧没出事"。
  - 在 macOS 上 `_ = os.Chmod` 仍然执行，如果目标文件是被硬链接共享的（`cua` 的 profile 目录），`chmod` 会**改变所有链接的权限**——这个副作用在忽略错误后依然发生。Windows 上则无此副作用。
- 与 DSH 原版的差异：DSH `cua` 的写入同样不检 chmod 结果；行为一致，但 Go 版应显式表达"这是 POSIX-only"。
- 建议修法：改为 `_ = fsmode.Restrict(name, 0o644)`，并在注释里写明"Windows 上 0644 无意义"。

### 4. `liveshare.publishClaim`：`os.Link` 在 Windows 上是硬链接（NTFS 要求同卷 + 需要权限），失败分支与"另一个 host 持有"混同一个 `false`
- 位置：`packages/experimental/liveshare/owner_host_claim.go:122`
- 代码：
```go
func publishClaim(path string, record []byte, hostID string) bool {
	staged := path + "." + hostID + ".tmp"
	if err := os.WriteFile(staged, record, 0o600); err != nil {
		return false
	}
	defer os.Remove(staged)
	if err := os.Link(staged, path); err != nil {
		return false
	}
	return true
}
```
- Windows/macOS 上的实际后果：
  - 调用方把 `false` 一律翻成 `OwnerHostClaimHeldError{HolderPid: os.Getpid()}`（`:104-110` 附近）。于是 Windows 上任何**非"名字已存在"**的链接失败都会被误报成"LiveShare owner state 已被 dsh pid <自己> 持有"。
  - Windows 上可以让 `os.Link` 失败的原因，除 `ERROR_ALREADY_EXISTS` 外还有：`ERROR_NOT_SAME_DEVICE`（staged 与 path 理论上同目录，风险低）、`ERROR_ACCESS_DENIED`（目标路径在受 ACL 保护目录，例如被目录沙箱/ACL 收敛过）、`ERROR_TOO_MANY_LINKS`，以及 **FAT32/exFAT/部分网络重定向盘不支持硬链接**（`ERROR_INVALID_FUNCTION`）。后两种在企业里很常见：家目录被重定向到网络共享。
  - macOS：`link(2)` 在 APFS 正常；在 SMB 挂载点同样可能 `EPERM`。
  - 与 P1-5（attachment）不同，这里的失败是**假的"已被占用"**，会让第二个 host 直接放弃，用户看到"另一个进程持有"，而实际上根本没有别的进程。
- 与 DSH 原版的差异：DSH 用 `link` 做"独占发布"，并**区分** `EEXIST` 与其他错误（`fs.link` 的 errno 可区分）。Go 版把 `error` 塌缩成 `bool`，把这种区分能力丢了——这在 POSIX 上也有问题，只是 Windows 上更容易被触发。
- 建议修法：`publishClaim` 返回 `(published bool, err error)`，`fs.ErrExist` 才算"已被持有"，其他错误向上抛；Windows 上若判定文件系统不支持硬链接，退化为 `os.OpenFile(path, O_CREATE|O_EXCL)`（独占创建就是它们真正要的语义）。

### 5. `attachment-local` 的 `os.Link` 同样把"非 EEXIST"以外的失败当普通写失败，且 Windows 上不支持硬链接的卷会整条附件链路失败
- 位置：`packages/attachment/attachment-local/store.go:288`、`:420`
- 代码：
```go
	if err := os.Link(source, target); err != nil {
		if !errors.Is(err, fs.ErrExist) {
			return writeFailed(err)
		}
```
- Windows/macOS 上的实际后果：
  - 这一处比 P1-4 **好**：它至少区分了 `fs.ErrExist`。但它把 `fs.ErrNotSupported`/`ERROR_INVALID_FUNCTION`（非 NTFS 卷）当作真正的 `writeFailed`，于是"在 exFAT 移动盘/网络重定向的家目录上保存附件"在 Windows 上直接失败，而在 Linux 上毫无问题。
  - macOS 上 `os.Link` 对**目录**会失败（`EPERM`），但这里只对文件用，风险较低；SMB 卷上仍有 `EPERM`。
  - 与 P0-3 叠加：即便链接成功，随后 `MakeReadOnly` 让对象变成只读，Windows 上的清理路径就再也删不掉它。
- 与 DSH 原版的差异：DSH 在 Windows 上用的是 `win32.ts` 的 `MoveFileExW(MOVEFILE_WRITE_THROUGH)` 发布（见 `session-persistence-sqlite/publish_windows.go` 的注释），**不用硬链接**——attachment 包没有承袭这个 Windows 发布器。
- 建议修法：在 Windows 上改走 `jsonl.PublishNewFileWin32` 那套 `MoveFileExW`（无覆盖语义正是它表达的），或在 `fs.ErrNotSupported` 时退化为 `os.OpenFile(O_EXCL)` + 复制。

### 6. `sandbox.WritableRoots` 在 Windows 上把 `CanonicalPath("/tmp")` 塞进可写白名单——一个 Windows 上不存在的根
- 位置：`packages/sandbox/sandbox/roots.go:148`
- 代码：
```go
	roots, err := WorkspaceWritableRoots(policy)
	if err != nil {
		return nil, err
	}
	return dedupe(append(roots, CanonicalPath("/tmp"), CanonicalPath(NodeTmpdir()))), nil
```
- Windows/macOS 上的实际后果：
  - `CanonicalPath` 在 realpath 失败时**原样返回**（`:88-93`："It returns the spelling as-is when resolution fails"），所以 Windows 上白名单里会稳定多出一个字面量 `\tmp` 或 `C:\tmp` 条目（取决于 cwd 所在卷）。这个条目指向一个**通常不存在、但也可能恰好存在**的目录。
  - 风险不在"多一条无用项"，而在**多一条会用错语义匹配的项**：`IsPathUnder` 的第一段是**词法**比较（`fs-sandbox/containment.go:33-44`），`\tmp` 与 `\tmpfoo` 会用分隔符前缀区分（正确），但 `CanonicalPath` 在 Windows 上 failing-path 的拼写与用户实际给的路径拼写可能不一致（大小写/长名/短名 8.3），从而落到第二段 `os.SameFile` 祖先回溯（那是正确的，代价是每次写都多做一串 stat）。
  - macOS：`/tmp` 是 `/private/tmp` 的符号链接，`CanonicalPath` 会解析成 `/private/tmp`；这本身正确（`WorkspaceWritableRoots` 的检查对 symlink 会报 `SANDBOX_INVALID_ROOT`，但这里绕过了 `additionalRoot`），于是 macOS 上白名单里同时出现 `/tmp` 与 `/private/tmp` 两个拼写，`dedupe` 按字符串去重**不会**合并它们——无害但冗余。
- 与 DSH 原版的差异：DSH 在 `win32` 上 `os.tmpdir()` 走 `TEMP`/`TMP`，且它把 `/tmp` 的 grant 表述为"ephemeral `/tmp` mount"（bwrap 专用，`:9` 的注释自己写了"bwrap and Landlock dialects keep their own grant spellings"）。Windows 链（`RunnerWindowsAcl`）并不消费这个白名单，但这个函数是**跨方言共享**的，`fs-sandbox` 那个**进程内围栏**会消费它（`fs-sandbox/index.go:162`），而进程内围栏在所有平台都启用。
- 建议修法：
  ```go
  if runtime.GOOS == "windows" {
      return dedupe(append(roots, CanonicalPath(NodeTmpdir()))), nil   // 只有 os.tmpdir() 有意义
  }
  return dedupe(append(roots, CanonicalPath("/tmp"), CanonicalPath(NodeTmpdir()))), nil
  ```

---

## P2

### 1. `startup_diagnostics.go`：`os.Chmod(logDir, 0o700)` 失败 → 整份诊断报告写不出去
- 位置：`apps/cli/startup_diagnostics.go:77`
- 代码：
```go
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return writeUnwritableReport(write, err, report)
	}
	if err := os.Chmod(logDir, 0o700); err != nil {   // :77
		return writeUnwritableReport(write, err, report)
	}
```
- 影响：`writeUnwritableReport` 会退化为把整份报告打到终端（**不算致命**），所以定 P2。但这是"启动失败时才有价值"的诊断链路，恰恰在启动环境最不稳定时执行；Windows 上 `logDir` 可能是新建的，`Chmod` 成功概率高，但若 `logs` 目录是**继承来的**（上次运行留下）且带 ACL 拒绝，`Chmod` 会失败并让诊断文件落不了盘。macOS 上无误。
- 建议：`fsmode.Restrict(logDir, 0o700)`。

### 2. `startup_diagnostics_test.go`：断言 `logs` 目录 mode == 0700、报告文件 mode == 0600
- 位置：`apps/cli/startup_diagnostics_test.go:70-71`、`:89-90`
- 代码：
```go
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("logs mode %v, want 0700", info.Mode().Perm())
	}
```
- 影响：测试对平台假设没有任何 guard（对比 `packages/fs/fs-local/fs_local_test.go:1124` 就有 `runtime.GOOS != "windows" &&` 的先例）。Windows 上 `Mode().Perm()` 只反映只读位（通常 0666 或 0444），断言必然失败。当前 Windows CI 只跑 4 个包（`.github/workflows/windows-parity.yml` 只列 `win32-process`/`sandbox-windows-acl`/`tool-pwsh`/`ssh-helper-runtime`），所以这个红色测试**尚未暴露**——一旦扩大 Windows 测试面就是第一批失败。
- 建议：加 `if runtime.GOOS == "windows" { t.Skip("Windows has no POSIX mode") }`，或断言改为平台分支。

### 3. 同类未经平台 guard 的权限断言散落在 attachment / crash-report / tray 测试里
- 位置：`packages/attachment/attachment-local/store_test.go:129,133,158`、`store_spec_test.go:161,165,169,177`、`file_store_spec_test.go:137,233,412,434`、`apps/desktop/crash_report_test.go:107`、`apps/desktop/tray_test.go:174`、`apps/desktop/update_helper_test.go:97`
- 代码（示例，`attachment-local/store_test.go:129`）：
```go
		if info.Mode().Perm() != 0o400 {
```
- 影响：与 P2-2 同因。`attachment` 那组尤其值得注意：它们断言的就是 P0-3 那个"对象只读"行为，所以在 Windows 上**产品行为和测试断言同时不成立**，测试本身不能作为跨平台的证据。
- 建议：统一引入一个 `test-support` 的 `POSIXMode(t)` 跳过器。

### 4. `stat_windows.go` 把 `Mode().Perm()` 直接当作 mode 上报给上层
- 位置：`packages/fs/fs-local/stat_windows.go:49`
- 代码：
```go
	out := &rawStat{size: info.Size(), mode: uint32(info.Mode().Perm())}
```
- 影响：`rawStat.mode` 会被 `fsio.go:394` 截成 `& 0o777` 放进 `PathInfo.Mode`，然后被 `index.go:410/439/525` 当作"保留原权限"再传给 `WriteFileAtomic`。Windows 上这个值的实际含义是"只读位→0444，否则 0666"（Go 的 `Mode().Perm()` 在 Windows 上恒为 `0666` 或 `0444`）。于是**每次编辑一个普通文件都会把它写成 0666**，编辑一个只读文件会把它写成 0444（并因此让下一次拒绝写入）。
  - 这在 Windows 上是"看起来对、语义错"：它不会崩，但把"保留原权限"变成了"强制 0666/0444"。相比 P0-1，后果温和（0666 是 Windows 的常规新建默认），故列 P2。
  - macOS 上无此问题。
- 建议：Windows 上 `PathInfo.Mode` 应表达为 `0444`/`0666` 之外的一个"未知"哨兵，并让 `WriteFileAtomic` 在 mode 为哨兵时用默认值 + `MakeReadOnly` 表达只读意图。

### 5. `ripgrep` sidecar 路径拼接：`<exe>-rg` 在长路径下会越过 MAX_PATH，且 Windows 上未做 `\\?\` 命名空间化
- 位置：`packages/util/ripgrep/index.go:45-52`
- 代码：
```go
func sidecarPath(execPath string) string {
	if goos == "windows" {
		dir, base := filepath.Dir(execPath), filepath.Base(execPath)
		name := strings.TrimSuffix(base, filepath.Ext(base))
		return filepath.Join(dir, name+"-rg.exe")
	}
	return execPath + "-rg"
}
```
- 影响：`execPath` 已接近 260 时（用户把 app 装在很深的目录，Windows 上很常见），拼上 `-rg.exe` 会超限；`os.Stat` 在没有 `\\?\` 前缀时会返回 `ENAMETOOLONG`/`ERROR_PATH_NOT_FOUND`，函数静默回落到 `PATH` 上的 `rg`，于是打包好的 sidecar 永远用不上，而用户不被告知。
  - 仓库在 `session-persistence-jsonl/win32_windows.go:53` 已有 `longPath()` 做命名空间化，`fs-local/win32_windows.go:68` 也有 `toNamespacedPath`，但 `ripgrep` 没有复用。
- 建议：Windows 分支用同一份 `toNamespacedPath` 后再 `os.Stat`；或把 sidecar 名字缩短（例如 `<dir>/rg.exe`）。

### 6. `artifact.go:184` 的 `os.MkdirAll(directory, 0o755)` 是 POSIX-only 的意图
- 位置：`packages/experimental/environment-ssh/artifact.go:184`
- 代码：
```go
	if directory := filepath.Dir(outputPath); directory != "" {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return err
		}
	}
```
- 影响：`MkdirAll` 本身在 Windows 上不会失败（mode 被忽略到只剩"是否只读"），所以不是故障点；但它与同一个函数里 P0-2 的 `Chmod` 构成"照着 POSIX 抄"的一组。列在这里是为了标注：`MkdirAll` 的 mode 参数在 Windows 上是无害的**丢弃**，而 `Chmod` 不是——作者在同一函数里对两个同类 API 的假设不一致。
- 建议：与 P0-2 一并处理，加注释说明 `MkdirAll` 的 mode 在 Windows 上被忽略。

### 7. `Close` 的"Windows 才提示一次"分支：`runtime.GOOS != "windows"` 直接 hide，macOS 上无提示
- 位置：`apps/desktop/app.go:321`
- 代码：
```go
		hide := func() { window.Hide() }
		if runtime.GOOS != "windows" {
			hide()
			return
		}
		state.notice.Close(state.messages, hide, func() { window.Show(); window.Focus() })
```
- 影响：这是**有意**的 DSH parity 偏差（`background_notice.go` 的头注释写明"), 但方式值得记录：macOS 上窗口被隐藏后只能靠 Dock 图标或第二次启动恢复，而 `WindowCloseHidesWithoutTray("darwin")` 返回 `true`（`window_close.go:46`）——即 **macOS 被判定为"可以隐藏"**。这在 macOS 上成立的前提是 Dock 图标存在；Wails 的 macOS 构建如果是 `LSUIElement`（无 Dock 图标）就会重现用户报的"关不掉也叫不回来"。仓库里没有找到强制"macOS 必须有 Dock 图标"的配置校验。
- 建议：在 macOS 上校验 `Info.plist` 无 `LSUIElement`，或者与 Linux 一样按"是否有任何回程入口"决定是否隐藏。

---

## 已正确处理（抽样，供交叉核对）

- `packages/preset/agent-preset/private_windows.go:63-73` — 用 `everybodyCanWrite` 读 DACL（Everyone / Authenticated Users / Builtin Users + 写权限掩码），并在失败时 `tightenToUser` 修复。**这正是用户报的故障 1 的正确解法**；配套 `private_unix.go` 的 `Mode().Perm()&0o022` 只在 POSIX 编译。
- `packages/util/fsmode/fsmode.go:29-36` — `Chmod` 在 Windows 上返回 `ErrNoPOSIXMode` 而不是调用 `os.Chmod`；`:41-46` 的 `Restrict` 吞掉该错误。**文档注释把 DSH 的 `process.platform === 'win32'` 依据写清楚了**，是仓库里唯一正确的抽象。
- `packages/attachment/attachment-local/store.go:189-193` — 用 `fsmode.Restrict(target, 0o700)` 而不是 `os.Chmod`，注释直接指向 `packages/util/fsmode`。**正确**（同一文件 `:300/:435` 的 `MakeReadOnly` 是另一个问题，见 P0-3）。
- `packages/skill/tool-workspace-dependencies/index.go:495-497、:509-524` — 目录/文件拷贝路径显式用 `fsmode.Restrict`，并且 `:510-513` 在 Windows 上把文件 mode 强制成 `0o644`（"advisory on Windows"）。**正确**。
- `packages/storage/storage-json/atomic.go:53-59` — `fsyncDirectory` 在 `runtime.GOOS == "windows"` 时 `return nil`，注释写明"Windows skips this unsupported operation"。**正确**（Windows 上没有目录 fd）。
- `packages/attachment/attachment-local/store.go:170-178` — 同款 `syncDirectory` 的 Windows 短路。**正确**。
- `packages/session/session-persistence-jsonl/publish_unix.go:1` + `win32_windows.go` / `publish_windows.go` — 发布语义整体按平台分文件：POSIX 用 `link(2)` + 目录 fsync，Windows 用 `MoveFileExW(MOVEFILE_WRITE_THROUGH)` + 分阶段目录发布。**这是仓库里跨平台分文件做得最完整的一处**，`session-persistence-sqlite` 还复用了它（`publish_windows.go:14-19`）。
- `packages/session/session-persistence-jsonl/lease_unix.go:46` vs `lease_windows.go:66-80` — POSIX 用 `flock(LOCK_EX|LOCK_NB)` 并做 inode 复检，Windows 用**命名内核信号量**（`Local\dsh-session-lock-<sha256(lower(abs))>`），与 DSH 的 `acquireLockHandleWin32` 同机制。**正确**，且 `win32_durable.go:122-129` 的 `strings.ToLower(absolute)` 显式处理了 Windows 路径大小写不敏感。
- `apps/desktop/window_close.go:42-47` — `WindowCloseHidesWithoutTray` 在"无托盘"时返回 `false`，:29-40 的注释完整说明了**用户报的故障 3** 的成因与修法；`app.go:294-311` 在无托盘时改为走 `state.app.Quit()`（经过 `ShouldQuit` 的确认），而不是 hide。**正确**。
- `apps/desktop/tray.go:136-142` — `ProbeTray` 在 Linux 上检查 `DISPLAY`/`WAYLAND_DISPLAY` + `DBUS_SESSION_BUS_ADDRESS`（或 `/run/user/<uid>/bus` 是否存在，`:181-184` 用 `os.Stat`），无会话总线则在启动前就降级。**正确**。
- `apps/desktop/tray_wiring.go:87-107` — 降级时把托盘动作搬进应用菜单（`TrayFallbackMenu` 含"打开窗口"+"退出"），保证"没有任何东西能把窗口叫回来"不会发生。**正确**。
- `packages/subprocess/subprocess-local/terminal.go:401-414` — Windows 上 `SIGINT` 改为写 `\x03` 交付（Ctrl-C 的真实路径），`SIGTSTP`/`SIGHUP` 明确返回"unsupported on Windows"而不是假装成功。**正确**。
- `packages/fs/fs-sandbox/containment.go:57-58` — `DefaultCaseSensitive = runtime.GOOS != "windows"`，并且 `:29-45` 的 `isLexicallyUnder` 在大小写折叠后比较；`:46-79` 在词法不匹配时回落到 `os.SameFile` 祖先回溯，能吃掉 Windows 8.3 短名与大小写别名。**正确**（唯一可议之处是 macOS 大小写不敏感卷被当作大小写敏感，见下）。
- `packages/sandbox/sandbox/roots.go:54-65` — `samePath` 在 Windows 上 `strings.EqualFold`，其余平台精确比较。**正确**。
- `packages/fs/fs-local/fsio.go:132` — `ExpandHomePrefix` 只在 Windows 上认 `~\`。**正确**。`:168-174` 的盘符相对路径（`C:foo`）只在 Windows 上走 `filepath.Abs`。**正确**。
- `packages/util/atomic-write/errno_windows.go:55-73` — `probeProcess` 用 `OpenProcess` + `STILL_ACTIVE` 复刻 `uv_kill(pid,0)`，`ERROR_INVALID_PARAMETER` → `ESRCH`。配套 `index.go:66-80` 对 `EACCES`/`EBUSY`/`EPERM` 做有界指数退避重命名。**正确**。
- `packages/util/native-command/host_environment.go:75-80`、`packages/util/launch-environment/index.go:65-71`、`packages/subprocess/subprocess-local/index.go:267-277`/`runner_launch.go:252-262` — 环境变量名在 Windows 上 `ToUpper`/`EqualFold` 折叠，POSIX 保持精确；`runner_launch.go:102` 还对盘符用 `EqualFold` 比较。**正确**。
- `packages/subprocess/subprocess-local/windows_inspector_windows.go:58-75` — `ForegroundPgid` 退化为 shell pid、`taskkill /T /F` 清理进程树；`packages/subprocess/win32-process/process_windows.go:130-147,241-249` 创建 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 的杀进程 Job 并把子进程挂进去（**这才是 Windows 上正确的进程树清理**，`spawn_windows.go` 的 `taskkill` 只是兜底）。**正确**。
- `cmd/zeokeel/main.go:14-17` — `signal.Notify(signals, os.Interrupt, syscall.SIGTERM)`；`syscall.SIGTERM` 在 Windows 上编译通过但永不送达（无此信号），实际退出路径是 `os.Interrupt`/ConsoleCtrlHandler —— 可接受，但属"该有分支却没有"的边界（见下文说明）。
- `internal/winsafe/winsafe.go` — 把 Windows 非法文件名（`nul.json`、尾随点）用 `%XX` 转义提交，让 golden fixture 能在各平台 checkout。**正确的工程处理**。
- `packages/experimental/liveshare/process_alive_windows.go`、`packages/util/atomic-write/errno_windows.go`、`packages/boot/plugin-market/proc_windows.go`、`apps/desktop/process_group_windows.go`、`packages/mcp/mcp-client/child_windows.go`、`packages/experimental/environment/daemon_exec_windows.go` — 每一个 `*_unix.go` 都有对应的 `*_windows.go`，交叉编译通过（本次用 `GOOS=windows go build -tags purego` 验证）。**覆盖完整**。
- `.github/workflows/windows-parity.yml:41-48` — Windows 真机只跑 4 个包，且用 `ZEOKEEL_REQUIRE_*` 区分"环境缺失"与"真实失败"。**方法正确**，但也解释了为什么上面那些测试断言还没暴露（见 P2-2/P2-3）。

---

## 补充：审计范围与方法

**检查的目录/文件**（`*_test.go` 一并看平台假设；跳过 `frontend/`、`third_party/`）：

- `apps/cli/` — `startup_diagnostics.go`、`startup_diagnostics_test.go`、`profile_boot.go`、`main.go`、`plugins.go`、`dump_config.go`
- `apps/desktop/` — `app.go`、`window_close.go`、`tray.go`、`tray_wiring.go`、`background_notice.go`、`crash_report.go`、`menu.go`、`update.go`、`update_download.go`、`update_install.go`、`update_helper.go`、`update_helper_proc_{unix,windows}.go`、`process_group_{unix,windows}.go`、`login_shell_environment.go`、`external.go`、`paths` 相关（`shellDataDir`/`shellLogDir`/`CrashLogDir`）
- `apps/desktop-host/` — `cli.go` 等（信号与启动路径）
- `cmd/zeokeel/main.go`
- `internal/` — `winsafe/`、`cliaccounttest/`、`nodeos/`、`browsermcp/`、`packaged/`、`workspacetest/`
- `packages/util/` — `fsmode/`（全文）、`atomic-write/`（`index.go`、`errno_{unix,windows}.go`）、`native-command/`（`runner*.go`、`host_environment.go`、`path_opener.go`、`file_applications_windows_shell.go`）、`ripgrep/`、`launch-environment/`、`home-paths/`、`ico/`
- `packages/fs/` — `fs-local/`（`fsio.go`、`stat_{unix,windows}.go`、`win32_windows.go`、`url.go`、`index.go`）、`fs-sandbox/`（`containment.go`、`index.go`）、`fs-patch/`、`tool-fs/`、`tool-str-replace-editor/`、`tool-fs-search/`、`fs/`（PARITY）
- `packages/session/` — `session-persistence-jsonl/`（`lease_{unix,windows}.go`、`publish_unix.go`、`win32_durable.go`、`win32_windows.go`、`generation.go`、`generation_seams.go`、`format.go`、`index.go`）、`session-persistence-sqlite/`（`sqlite.go`、`cold.go`、`publish_{unix,windows}.go`、`directory_{unix,windows}.go`、`persistence.go`）、`session-format-v3-to-v4/`
- `packages/sandbox/` — `sandbox/roots.go`、`sandbox-local/`（`index.go`、`profiles.go`、`landlock_run*.go`）、`sandbox-windows-acl/`、`sandbox-policy/`
- `packages/subprocess/` — `subprocess-local/`（`spawn.go`、`spawn_{unix,windows}.go`、`terminal.go`、`process_inspector.go`、`process_inspector_{unix,windows}.go`、`windows_inspector*.go`、`windows_job_windows.go`、`linux_launch_files.go`、`linux_scope*.go`、`output.go`、`shell_activity.go`、`runner_launch.go`、`index.go`）、`win32-process/`（`process_windows.go`、`abi*`）
- `packages/ssh/` — `ssh/`（`helper.go`、`helper_entry.go`、`helper_signals_{unix,other}.go`、`helper_processes.go`、`index.go`、`schemas.go`）、`ssh-helper-runtime/`、`subprocess-ssh/`
- `packages/attachment/` — `attachment-local/`（`store.go`、`request_image.go`、测试）
- `packages/storage/` — `storage-json/`（`atomic.go`、`per_record_unit.go`、`index.go`）、`storage-sqlite/schema.go`
- `packages/preset/agent-preset/` — `private_{unix,windows}.go`、`skills.go`
- `packages/credentials/credentials-local/` — `index.go`（`assertOwnerOnly` 的 Windows 短路）
- `packages/skill/` — `tool-workspace-dependencies/`、`skill-filesystem/`、`skill-office/`
- `packages/experimental/` — `environment-ssh/`（`artifact.go`、`bootstrap.go`、`openssh.go`）、`environment/`（`daemon_exec_{unix,windows}.go`）、`liveshare/`（`owner_host_claim.go`、`owner_credential_file.go`、`process_alive_{unix,windows}.go`）、`cua/`、`cua-windows/`、`cua-macos/`、`computer-use-cua-driver-native/`、`speech-to-text-sensevoice/`、`forge-gitlab/`
- `packages/spill/spill-local/` — `cleanup_{unix,windows}.go`、`store.go`、`cleanup.go`
- `packages/connector/`、`packages/identity/`、`packages/ptc-runtime/ptc-runtime-node/`、`packages/document/office-kit/`、`packages/deliverables/workspace-changes/`、`packages/host/`（`open-in-app/`、`directory-picker-*`）、`packages/client/product-analytics/`、`packages/settings/`、`packages/shell/`、`packages/workspace/workspace/`、`packages/web/`、`packages/mcp/mcp-client/`、`packages/boot/`（`app-boot/`、`plugin-market/`）、`packages/context/agent-instructions/`、`packages/schedule/`、`packages/subagent/`、`packages/api/`（`workspace-files/`、`terminal-controller/`、`workspace-controller/`）
- 构建/CI：`go.mod`、`Makefile`（Windows syso/icon 目标）、`.github/workflows/ci.yml`、`windows-parity.yml`、`macos-parity.yml`、`release.yml`

**方法**：按 9 类逐类 grep 定位（`os.Chmod` / `Mode().Perm()` / `OpenFile(mode)` / `os.Rename` / `os.Link` / `SIGTERM` 系列 / `syscall.Kill` / `Flock` / `runtime.GOOS` / `os.TempDir` / `MkdirTemp` / `HasSuffix(".exe")` / `EqualFold` / `\r\n` / `/tmp`），每一处命中读上下文并追踪调用方；对 `runtime.GOOS` 的 64 个文件逐一确认分支语义；对 6 组 `*_unix.go` 确认 `*_windows.go` 配对存在；用 `GOOS=windows CGO_ENABLED=0 go build -tags purego` 验证 `ssh`/`environment-ssh`/`liveshare` 三个高风险包**可以**交叉编译（即下列问题全是**语义**问题，不是编译问题）。

**未能验证的部分**（环境限制，需真机复核）：
1. Windows 上 `os.Chmod` 对**已被杀软/索引器短暂占用**的文件到底多久返回失败 —— P0-1/P1-1/P1-2 的触发概率取决于此，本机无法复现。
2. macOS 上 `attachment` 的 `0o400` + `unlink` 在 APFS 与 SMB 网络卷上的差异（本机只有 Linux）。
3. `RunnerWindowsAcl` 在**非管理员**（中等完整性级别）下的实际可用性 —— `windows-parity.yml:80-90` 探测了完整性级别，但仓库里没找到"非管理员时降级"的产品代码路径；这条本次只做标注，未列为缺陷（无法确认 DSH 原版在非管理员下的行为）。
4. `macOS` 大小写不敏感卷：`fs-sandbox/containment.go:58` 的 `DefaultCaseSensitive = runtime.GOOS != "windows"` 把 macOS（APFS 默认大小写不敏感）当成大小写敏感。这在**纯路径字符串**比较上会误判大小写别名（`/Users/x/Proj` vs `/Users/x/proj`），但同一个 `IsPathUnder` 有 `os.SameFile` 祖先回溯兜底（`:65-77`），所以**实际不会误放行**，最多多几次 stat。因后果温和且与 DSH 的 `process.platform` 判断一致，未列为缺陷，仅在此说明。
5. `cmd/zeokeel/main.go:16` 的 `syscall.SIGTERM` 在 Windows 上不送达 —— Go 的 `os/signal` 在 Windows 上把 `Interrupt` 映射到 Ctrl-C/Ctrl-Break，`SIGTERM` 恒不触发。这意味着 **Windows 上 CLI 进程无法被 `taskkill`（不带 `/F`）优雅停止**，只能 `TerminateProcess`（无清理）。这与 DSH 在 Windows 上的行为差异未被任何注释覆盖，但属"Windows 无 POSIX 信号"的平台事实而非移植错误，故不列缺陷。