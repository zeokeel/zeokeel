# ZeoKeel Helm chart

在 Kubernetes 中部署 ZeoKeel（规格第 15.3.1 节，P1）。运行时只依赖外部 PostgreSQL 19；多实例共享附件存储（ReadWriteMany 卷或 S3）。

## 首次安装

`zeokeel init` 只执行一次。它以 `zeokeel_admin` 连接数据库，创建角色、schema 和平台表，并为 `zeokeel_migrator`、`zeokeel_runtime` 生成随机密码。init 写不了 Kubernetes Secret，所以要在**集群外**（或一次性 Pod）执行，再把生成的密码交给 chart 使用的 Secret。

### 1. 准备 PostgreSQL 19（DBA，超级用户执行）

```sql
SET password_encryption = 'scram-sha-256';
CREATE ROLE zeokeel_admin LOGIN CREATEROLE BYPASSRLS PASSWORD '<安装人员设定>';
CREATE DATABASE zeokeel OWNER zeokeel_admin;
GRANT pg_read_all_stats TO zeokeel_admin WITH ADMIN OPTION;
```

`pg_hba.conf` 中平台的三个登录角色使用 `scram-sha-256` 认证。

### 2. 在集群外执行 init

需要一台能连上数据库的机器，上面放发布包中的 `zeokeel` 二进制（或用容器镜像 `docker run --rm -v "$PWD:/work" -w /work <镜像> init …`）。

```sh
mkdir -p zeokeel-secrets && cd zeokeel-secrets
umask 077
openssl rand -base64 32 > kek                     # KEK：离线另存一份，丢失后加密数据无法恢复
printf '%s' '<首个平台管理员密码>' > platform_admin_pw
printf '%s' '<zeokeel_admin 数据库密码>' > admin_db_password   # --admin-url 不得含密码（第 15.2 节）

# 最小配置文件：init 只用到数据库地址与 KEK；数据库地址与 values.yaml 中 config.database 一致
cat > zeokeel.yaml <<'EOF'
server:
  public_url: "https://zeokeel.example.com"
database:
  url: "postgres://zeokeel_runtime@postgres.example.svc:5432/zeokeel?sslmode=verify-full"
  runtime_password_file: ./runtime_pw
  migrator_url: "postgres://zeokeel_migrator@postgres.example.svc:5432/zeokeel?sslmode=verify-full"
  migrator_password_file: ./migrator_pw
security:
  kek_file: ./kek
EOF

zeokeel init --config zeokeel.yaml \
  --api-group paas.example.com \
  --admin-url 'postgres://zeokeel_admin@postgres.example.svc:5432/zeokeel?sslmode=verify-full' \
  --admin-db-password-file admin_db_password \
  --admin-username admin \
  --admin-password-file platform_admin_pw \
  --migrator-password-file migrator_pw \
  --runtime-password-file runtime_pw
```

- `--api-group` 必填，初始化后不可修改（第 5.2.4 节）。
- `--migrator-password-file`、`--runtime-password-file` 把生成的密码写入文件，不在终端显示。

### 3. 把密码写入 Secret

```sh
kubectl create secret generic zeokeel-secrets -n zeokeel \
  --from-file=kek=kek \
  --from-file=runtime_pw=runtime_pw \
  --from-file=migrator_pw=migrator_pw \
  --from-file=admin_db_password=admin_db_password
```

| 键 | 用途 |
|---|---|
| `kek` | 32 字节 Base64 KEK，挂载为 `/run/secrets/zeokeel/kek` |
| `runtime_pw` | `zeokeel_runtime` 的密码 |
| `migrator_pw` | `zeokeel_migrator` 的密码 |
| `admin_db_password` | `zeokeel_admin` 的数据库密码，只给 pre-upgrade 升级 Job 用（连接地址不含密码，填在 `upgradeJob.adminURL`）；`upgradeJob.enabled=false` 时可以不建 |

写完 Secret 后删除本地的 `runtime_pw`、`migrator_pw`、`platform_admin_pw`、`admin_db_password`。KEK 另行离线保管。

### 4. 安装 chart

```sh
helm install zeokeel deploy/helm/zeokeel -n zeokeel \
  --set existingSecret=zeokeel-secrets \
  --set upgradeJob.adminURL='postgres://zeokeel_admin@postgres.example.svc:5432/zeokeel?sslmode=verify-full' \
  -f my-values.yaml          # config.server.public_url、config.database.*、ingress 等
```

### 5. 检查

```sh
kubectl -n zeokeel exec deploy/zeokeel -- /app/zeokeel doctor --config /etc/zeokeel/zeokeel.yaml
```

## 升级

先备份数据库和附件，然后执行 `helm upgrade`。chart 的 pre-upgrade Job 会先执行 `zeokeel upgrade`（连接地址取 `upgradeJob.adminURL`，密码取 Secret 中的 `admin_db_password`），成功后再滚动更新实例（第 15.4 节）。关闭这个 Job（`upgradeJob.enabled=false`）时，需在集群外先执行 `zeokeel upgrade --admin-url <不含密码的地址> --admin-db-password-file <文件>`。

## 监控

- `metrics.serviceMonitor.enabled=true`：从独立指标端口（`config.observability.metrics_listen`）抓取。
- `metrics.prometheusRule.enabled=true`：安装第 15.8 节告警规则（`files/zeokeel-alerts.yaml`）。这个文件是 `deploy/prometheus/zeokeel-alerts.yaml` 的副本，改完源文件后执行 `make deploy-sync` 同步。
