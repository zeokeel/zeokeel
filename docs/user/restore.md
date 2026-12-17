# 备份与恢复演练（compose 小规模部署）

本文说明如何为 docker compose 部署开启开箱备份，以及如何按步骤做一次完整的恢复演练（规格第 15.5 节，ADR-298）。已经有企业 DBA 和现成备份方案（例如 pgBackRest 全量 + WAL 归档）的部署，继续使用企业方案即可。本方案适合没有 DBA 的小规模部署，也可以作为兜底。

## 1. 备份什么

| 对象 | 位置 | 备份方式 | 备份文件 |
|---|---|---|---|
| 角色 | PostgreSQL 全局对象（zeokeel_admin、zeokeel_migrator、zeokeel_runtime、各应用角色） | `pg_dumpall --globals-only` | `globals.sql` |
| 数据库 | 数据库 `zeokeel`：平台库与全部应用的业务数据都在这里（第 4 章） | `pg_dump -Fc` | `zeokeel.dump` |
| 附件 | `files` 卷（`files.local.dir`） | tar | `files.tar.gz` |
| 数据库口令 | `db-credentials` 卷（init 生成的 runtime、migrator 口令） | tar | `db-credentials.tar.gz` |
| 助理工作区 | `users` 卷（`runtime.users_dir`），不含会话临时层 `sessions/` | tar | `users.tar.gz` |
| 工作区磁盘镜像 | `users/.disks/*.img`（`runtime.disk.mode=image`） | 停服后复制，或文件系统快照（见第 3 节） | `disks.tar.gz` |
| **KEK** | 宿主 `secrets/kek` | **不在备份内，必须离线另存**（例如保险柜或离线介质，与备份分开保管） | — |

KEK 丢失后，数据库中的加密字段（第三方凭据、通知渠道密钥等）无法解密，即使数据库备份完好也无法恢复。备份文件含数据库口令和角色口令摘要，`BACKUP_DIR` 只允许运维人员读取，并按企业要求复制到异地。

## 2. 开启定时备份

在 `.env` 中按需添加（括号内为默认值）：

```bash
BACKUP_DIR=./backups          # 备份写到宿主的这个目录（./backups）
BACKUP_AT=02:30               # 每天几点备份（02:30）
BACKUP_TZ=Asia/Shanghai       # 时区（Asia/Shanghai）
BACKUP_RETENTION_DAYS=14      # 保留天数，0 = 不自动清理（14）
```

启动备份 sidecar。它复用 compose 中已有的 `postgres:19.0` 镜像，不需要新镜像：

```bash
docker compose -f docker-compose.yaml -f docker-compose.sandbox.yaml -f docker-compose.backup.yaml up -d backup
# 没有启用助理电脑时去掉 -f docker-compose.sandbox.yaml
docker compose … -f docker-compose.backup.yaml run --rm backup --once     # 立即备份一次，确认可用
```

每次备份生成一个目录 `backups/<YYYYmmdd-HHMMSS>/`，内含第 1 节表中的文件，以及 `MANIFEST`（时间、PG 版本、磁盘镜像是否包含）和 `SHA256SUMS`。`backups/LATEST` 记录最近一次成功的备份，失败时生成 `backups/LAST_FAILED`，可以接入监控。顺序遵循第 15.5 节：先数据库，后文件。附件按内容哈希寻址，比数据库多出的文件不影响恢复。

## 3. 助理工作区与磁盘镜像的一致性

- **软限制（`measure`）或未启用助理电脑：** 工作区就是 `users` 卷中的普通文件，定时备份已经包含在 `users.tar.gz` 里。备份在线进行，正在写入的文件可能是中间状态，与员工在笔记本上备份的效果相同。
- **硬限制（`image`）：** 每位员工的工作区在一个 ext4 镜像 `users/.disks/<用户>.img` 里。镜像由 zeokeel 进程以 loop 设备挂载，挂载会一直保持，随时可能有写入。**在线直接复制得到的镜像可能不一致**，相当于断电瞬间的硬盘。因此定时备份默认**跳过**镜像，并在 `MANIFEST` 中记为 `disks=skipped`。推荐以下做法（任选其一）：
  1. **低峰期短暂停服（推荐，最简单）**：容器停止时会卸载全部镜像，镜像随即处于一致状态。
     ```bash
     docker compose … stop zeokeel
     docker compose … -f docker-compose.backup.yaml run --rm backup --once --with-disks
     docker compose … start zeokeel
     ```
     建议每周一次，安排在没有人使用助理的时段。停服期间员工无法访问平台。
  2. **文件系统快照**：Docker 数据目录（或 `users` 卷所在的磁盘）放在 LVM、ZFS 或 btrfs 上时，对其做快照，再从快照复制 `.disks` 目录。快照是瞬时的，不需要停服，但效果仍等同于断电时的盘，平台下次挂载时会自动检查文件系统。
  3. `BACKUP_DISKS_LIVE=1`：让定时备份也在线复制镜像。结果与快照一样只是崩溃一致，而且复制耗时更长，不一致的风险更大，**不推荐作为唯一手段**。

备份 sidecar 与 zeokeel 容器不共享挂载，所以 image 模式下 sidecar 看到的 `users/<用户>/` 是空目录，这是正常现象，数据都在镜像里。

## 4. 恢复演练

建议每季度在一台**演练机**上做一次：准备与生产相同版本的 compose 部署，把生产备份目录和离线保管的 KEK 复制过去。在生产环境恢复时，步骤完全相同。

1. **停服务**（保留数据库容器）：
   ```bash
   docker compose … stop zeokeel
   ```
2. **准备 KEK**：把离线保管的 KEK 放回 `secrets/kek`（属主 65532，权限 0400，见 [安装与部署](install.md)）。KEK 必须与备份时使用的是同一个。
3. **恢复数据库、files、users 与 `.disks`**：
   ```bash
   ls backups/                                         # 选择要恢复的备份
   docker compose … -f docker-compose.backup.yaml run --rm restore 20261215-023000 --yes
   # image 模式下，如果该备份没有包含磁盘镜像（disks=skipped），从最近一次停服备份中取：
   docker compose … -f docker-compose.backup.yaml run --rm restore 20261215-023000 --yes --disks-from 20261213-030000
   ```
   恢复脚本的执行顺序：校验 `SHA256SUMS` → 角色 → 删除并重建数据库 `zeokeel` → 清空后恢复 files → db-credentials → users → `.disks`。如果检测到 zeokeel 仍连着数据库，脚本会拒绝执行。只恢复部分对象时，可以用 `--skip-db`、`--skip-files`、`--skip-users`、`--skip-credentials`。
4. **恢复后检查（`zeokeel doctor --after-restore`）：**
   ```bash
   docker compose … run --rm zeokeel doctor --config /etc/zeokeel/zeokeel.yaml --after-restore
   ```
   `--after-restore` 在常规检查之外，还检查：
   - `files_after_restore`（附件完整性）：数据库中 `ready` 状态的附件在存储中都存在；
   - `workspaces`（**助理工作区与磁盘镜像完整**）：数据库中登记过工作区的员工，在 `runtime.users_dir` 下都有自己的目录；image 模式下 `.disks/<用户>.img` 也存在。未启用助理电脑时，这一项显示为 INFO 并跳过。

   有 `[ERROR]` 时先不要启动，按提示补齐：通常是附件或 `.disks` 没有恢复，或者恢复用的备份不对。
5. **启动并验证：**
   ```bash
   docker compose … up -d zeokeel
   ```
   - 用管理员登录，在系统状态页确认数据库、附件、运行环境都正常；
   - 打开一个应用，抽查最近的记录和附件能否打开（附件能打开，说明 KEK 与数据都正确）；
   - 启用了助理电脑时，用测试账号让助理执行 `ls /mnt/workspace && df -h /mnt/workspace`，确认工作区文件还在，image 模式下容量仍为配额；
   - 把恢复用的备份时间、用时、发现的问题记入运维记录。恢复点之后产生的数据会丢失，按企业要求评估这一损失是否可以接受。

## 5. 常见问题

- **`pg_restore` 报错：** 脚本会停下并提示。常见原因是演练机的 PostgreSQL 版本与备份时不同（`MANIFEST` 中有 `pg_server`），应使用同一大版本。
- **恢复后员工登录正常，但第三方集成报"无法解密"：** 使用的 KEK 不对。换成备份时的 KEK 后重启。
- **image 模式恢复后员工的工作区是空的：** 没有恢复 `.disks`。用 `--disks-from` 指定包含镜像的备份重新恢复 users，或从快照中复制 `.disks`。
