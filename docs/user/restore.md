# 备份与恢复演练（单 compose 部署）

本文适用于 `docker-compose.yaml` 的单机部署（规格第 15.5 节）。没有额外的备份 sidecar、备份脚本或 `.env`；备份对象就是宿主机上的 `./data` 与离线保管的 KEK。

## 1. 备份什么

| 对象 | 位置 | 说明 |
|---|---|---|
| 数据库 | `./data/pgdata` | PostgreSQL 数据（平台库与全部应用数据） |
| 附件 | `./data/files` | 附件内容 |
| 员工工作区 | `./data/users` | 工作区、会话 upper、`.disks/*.img` 磁盘镜像、桥 socket |
| 连接器 | `./data/connectors` | 已导入的连接器包（如有） |
| 口令与初始化标记 | `./data/secrets` | KEK、数据库口令、管理员初始密码、`.initialized` |
| Caddy 状态 | `./data/caddy` | 证书与配置（建议备份；丢失后 Caddy 会重新申请） |
| **KEK** | `./data/secrets/kek` | **必须另外离线保管**，不要与备份放在同一台机器；丢失后加密字段无法解密 |

rootfs 不在 `./data` 里：它在 `zeokeel` 镜像的 `/app/sandbox.img` 中，升级/恢复时由镜像版本决定，不需要备份。`./data` 中不应存在 `rootfs` 目录。

## 2. 做一次备份

推荐停服后复制，保证 PostgreSQL 与磁盘镜像一致：

```bash
docker compose down
ts=$(date +%Y%m%d-%H%M%S)
mkdir -p "backups"
cp -a ./data "backups/data-$ts"
# KEK 另外离线保存：
cp ./data/secrets/kek /离线存储/kek-$ts
docker compose up -d
```

`./data` 必须位于本地 ext4/xfs；不要直接复制正在运行的 `pgdata`（可能得到不一致的数据库），也不要在应用运行时只拉走 `users/.disks/*.img`。

如果使用外部 PG 或企业备份方案，由 DBA 按现有方案负责数据库；仍需备份 `files`、`users`、`connectors`、`secrets` 和 KEK。

## 3. 恢复演练

建议每季度在一台演练机上做一次；恢复时步骤相同。

1. **准备同版本 compose**：放置与备份时相同版本的 `docker-compose.yaml`，确保能拉取对应版本镜像。
2. **停服务并清空待恢复目录**（仅演练机/确认要覆盖时）：
   ```bash
   docker compose down
   rm -rf ./data
   cp -a /备份路径/data-YYYYmmdd-HHMMSS ./data
   ```
3. **恢复 KEK**：把离线保管的 KEK 覆盖回 `./data/secrets/kek`（权限 `0600`，属主 root）。KEK 必须与备份时是同一个。
4. **启动并检查**：
   ```bash
   docker compose up -d
   docker compose ps
   docker compose logs --tail=100 zeokeel
   docker compose exec zeokeel zeokeel doctor --after-restore
   ```
   `--after-restore` 在常规检查之外检查：
   - `files_after_restore`：数据库里 `ready` 状态的附件在存储中都存在；
   - `workspaces`：数据库登记的员工工作区在 `runtime.users_dir` 下存在，image 模式下 `.disks/<user>.img` 也存在；沙箱未启用时该项为 INFO 跳过。

   有 `[ERROR]` 时不要继续对外服务，先按提示补齐（通常是附件、`users/.disks` 或 KEK 不对）。

5. **业务验证**：
   - 用管理员登录，确认平台状态、最近记录、附件可打开；
   - 用测试账号让助理执行 `ls /mnt/workspace && df -h /mnt/workspace`，确认工作区文件还在；image 模式下容量仍为配额；
   - 记录恢复的备份时间、用时与问题。

## 4. 常见问题

| 现象 | 原因与处置 |
|---|---|
| 恢复后登录正常，但第三方集成报"无法解密" | KEK 不是备份时的同一份；换回原 KEK 后重启 |
| 恢复后员工工作区为空 | `./data/users`（尤其 `.disks/`）没有完整恢复，或使用了未停服的热拷贝；停服后用完整备份重新恢复 |
| `doctor --after-restore` 报附件缺失 | `./data/files` 未完整恢复或与数据库备份时间点不一致；用同一批次备份重新恢复 |
| `zeokeel` 启动后连不上数据库 | `./data/pgdata` 未完整恢复，或 compose 中的数据库口令与备份中的数据库不一致；保持备份里的口令，必要时同步 `ALTER ROLE` |
| 演练机升级到不同大版本后无法回退 | 跨大版本不支持直接回滚；演练使用与备份相同的大版本镜像 |

## 5. 重置与重新初始化

放弃现有数据时：

```bash
docker compose down
rm -rf ./data
docker compose up -d
```

这会重新生成 KEK、数据库与管理员随机密码；旧数据不可恢复。不要只删除 `./data/secrets/.initialized` 来"重新初始化"——数据库已存在时 `init` 会因同集群已有平台角色而失败。
