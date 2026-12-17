package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema"
	"github.com/zeokeel/zeokeel/internal/schema/bundle"
	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
)

// 连接数据库的 CLI 命令（第 15.2 节）：dsl schema、dsl export、app export、app import。
// 它们使用配置文件中的 runtime / migrator 连接（不使用 zeokeel_admin）。

func loadCLIConfig(d *deps, g *globalFlags) (*config.Config, error) {
	return config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
}

// withCLIPools 加载配置、打开连接池（filestore.go 的 openConfigPools）后执行 fn。
func withCLIPools(ctx context.Context, d *deps, g *globalFlags, instance string, fn func(ctx context.Context, cfg *config.Config, p *store.Pools) error) error {
	cfg, err := loadCLIConfig(d, g)
	if err != nil {
		return err
	}
	pools, err := openConfigPools(ctx, cfg, instance)
	if err != nil {
		return err
	}
	defer pools.Close()
	return fn(ctx, cfg, pools)
}

// readAPIGroup 读取本部署的 API 组名 dsl.api_group（只读平台事务）。
func readAPIGroup(ctx context.Context, db store.Beginner) (string, error) {
	var g string
	err := store.InTx(ctx, db, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession(""), ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			var err error
			g, err = store.GetSettingString(ctx, tx, store.SettingAPIGroup)
			return err
		})
	if err != nil {
		return "", fmt.Errorf("读取 API 组名 %s: %w", store.SettingAPIGroup, err)
	}
	return g, nil
}

// runDSLSchema 实现 zeokeel dsl schema：按本部署的 API 组名导出各 kind 的 JSON Schema。
func runDSLSchema(ctx context.Context, d *deps, g *globalFlags, out string) error {
	return withCLIPools(ctx, d, g, "cli-dsl-schema", func(ctx context.Context, _ *config.Config, p *store.Pools) error {
		group, err := readAPIGroup(ctx, p.Runtime)
		if err != nil {
			return err
		}
		return writeSchemaFiles(d.stdout, out, group)
	})
}

// publishedDSL 以应用 migrator 在只读事务中读取应用当前发布版本的 DSL 原始文本（dsl_version.sources，按资源顺序拼接）。
func publishedDSL(ctx context.Context, migrator *pgxpool.Pool, key string) (string, int, error) {
	n, err := store.AppNamesFor(key)
	if err != nil {
		return "", 0, err
	}
	var src string
	var no int
	missing := fmt.Errorf("应用 %s 不存在或尚未创建完成", key)
	var roleOK bool
	if err := migrator.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)`, n.MigratorRole).Scan(&roleOK); err != nil {
		return "", 0, fmt.Errorf("检查应用角色: %w", err)
	}
	if !roleOK {
		return "", 0, missing
	}
	err = store.MigratorTx(ctx, migrator, store.MigratorTxOptions{Role: n.MigratorRole}, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET TRANSACTION READ ONLY`); err != nil {
			return err
		}
		ok, err := sysdb.Provisioned(ctx, tx, key)
		if err != nil {
			return err
		}
		if !ok {
			return missing
		}
		st, err := sysdb.GetState(ctx, tx, n)
		if err != nil {
			return err
		}
		if st.PublishedVersionNo == nil {
			return fmt.Errorf("应用 %s 尚未发布", key)
		}
		no = *st.PublishedVersionNo
		v, err := sysdb.GetVersion(ctx, tx, n, no)
		if err != nil {
			return err
		}
		src = schema.JoinSources(v.Content, v.Sources)
		return nil
	})
	return src, no, err
}

// runDSLExport 实现 zeokeel dsl export：把当前发布版本的 DSL 写成第 5.3.3 节的目录。
func runDSLExport(ctx context.Context, d *deps, g *globalFlags, key, out string) error {
	return withCLIPools(ctx, d, g, "cli-dsl-export", func(ctx context.Context, _ *config.Config, p *store.Pools) error {
		src, no, err := publishedDSL(ctx, p.Migrator, key)
		if err != nil {
			return err
		}
		files, err := writeDSLDir(out, []byte(src))
		if err != nil {
			return err
		}
		fmt.Fprintf(d.stdout, "已导出应用 %s 的发布版本 %d：%d 个文件 → %s\n", key, no, len(files), out)
		return nil
	})
}

// appRecord 读取 platform.app 中应用 key 的名称与状态。
func appRecord(ctx context.Context, db store.Beginner, key string) (name, status string, err error) {
	err = store.InTx(ctx, db, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession(""), ReadOnly: true},
		func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT name, status FROM platform.app WHERE key = $1`, key).Scan(&name, &status)
		})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", fmt.Errorf("应用 %s 不存在", key)
	}
	return name, status, err
}

// systemCall 以 system 用户直接执行平台能力的处理函数（CLI 与能力共用校验、改写与平台审计）。
func systemCall(ctx context.Context, p *store.Pools, apiGroup, capability string, args map[string]any) (map[string]any, error) {
	return cliCall(ctx, p, apiGroup, contract.SystemUserID, capability, args)
}

// cliCall 以 user 身份直接执行平台能力的处理函数（不经授权检查：CLI 持有数据库连接，等同运维权限）。
func cliCall(ctx context.Context, p *store.Pools, apiGroup string, user uuid.UUID, capability string, args map[string]any) (map[string]any, error) {
	return cliCallWith(ctx, p, appLifecycle{apiGroup: apiGroup}, user, capability, args)
}

// cliCallWith 同 cliCall，生命周期由调用方给出（app import --into 需要草稿保存者，cliapp_release.go）。
func cliCallWith(ctx context.Context, p *store.Pools, lc appLifecycle, user uuid.UUID, capability string, args map[string]any) (map[string]any, error) {
	svc, err := platform.New(platform.Deps{DB: p.Runtime, Lifecycle: lc})
	if err != nil {
		return nil, err
	}
	spec, ok := svc.Spec(capability)
	if !ok {
		return nil, fmt.Errorf("%s 未注册", capability)
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	res, err := spec.Handler(ctx, &contract.Call{CapabilityID: spec.ID, Args: raw, RequestID: "cli-" + uuid.NewString(),
		Principal: &contract.Principal{UserID: user}})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if b, err := json.Marshal(res.Value); err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out, nil
}

// cliJob 是 platform.job 中 CLI 关心的字段。
type cliJob struct {
	Status    string
	Result    json.RawMessage
	LastError *string
}

// waitJob 轮询平台任务直到结束（succeeded / failed / dead / cancelled）。任务由运行中的 zeokeel serve（worker）执行。
func waitJob(ctx context.Context, db store.Beginner, id string, every time.Duration) (*cliJob, error) {
	for {
		var j cliJob
		err := readOnlyPlatform(ctx, db, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT status, result, last_error FROM platform.job WHERE id = $1`, id).Scan(&j.Status, &j.Result, &j.LastError)
		})
		if err != nil {
			return nil, fmt.Errorf("读取任务 %s: %w", id, err)
		}
		switch j.Status {
		case "succeeded", "failed", "dead", "cancelled":
			return &j, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(every):
		}
	}
}

// runAppExport 实现 zeokeel app export：以 system 用户执行 platform.app.export，等待导出任务完成（由运行中的 worker 执行），
// 再把任务结果中的 v2 导出包（.zeokeel.tar.zst）从附件存储复制到 --out 并校验 SHA-256。没有附件存储时写出 v1 导出包。
func runAppExport(ctx context.Context, d *deps, g *globalFlags, key, out string) error {
	return withCLIPools(ctx, d, g, "cli-app-export", func(ctx context.Context, cfg *config.Config, p *store.Pools) error {
		_, status, err := appRecord(ctx, p.Runtime, key)
		if err != nil {
			return err
		}
		if status != platform.AppActive && status != platform.AppDisabled {
			return fmt.Errorf("应用 %s 的状态为 %s，只能导出 active 或 disabled 的应用", key, status)
		}
		group, err := readAPIGroup(ctx, p.Runtime)
		if err != nil {
			return err
		}
		res, err := systemCall(ctx, p, group, "platform.app.export", map[string]any{"key": key})
		if err != nil {
			return err
		}
		jobID, _ := res["jobId"].(string)
		fmt.Fprintf(d.stdout, "导出任务 %s 已入队，等待 zeokeel serve（worker）执行…\n", jobID)
		job, err := waitJob(ctx, p.Runtime, jobID, time.Second)
		if err != nil {
			return err
		}
		if job.Status != "succeeded" {
			msg := ""
			if job.LastError != nil {
				msg = *job.LastError
			}
			return fmt.Errorf("导出任务 %s 结束状态为 %s：%s", jobID, job.Status, msg)
		}
		var r struct {
			Format  string `json:"format"`
			FileID  string `json:"fileId"`
			SHA256  string `json:"sha256"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(job.Result, &r); err != nil {
			return fmt.Errorf("解析导出任务结果: %w", err)
		}
		var n int64
		if r.SHA256 != "" {
			st, err := openFileStore(cfg, cfg.Files.Backend)
			if err != nil {
				return err
			}
			if n, err = copyObject(ctx, st, files.ObjectKey{App: key, SHA256: r.SHA256}, out); err != nil {
				return err
			}
		} else {
			if err := writeFileAtomic(out, []byte(r.Content)); err != nil {
				return err
			}
			n = int64(len(r.Content))
		}
		fmt.Fprintf(d.stdout, "已导出应用 %s（格式 %s，%d 字节）→ %s\n", key, r.Format, n, out)
		return nil
	})
}

// copyObject 把存储中的对象复制到文件 path（先写同目录临时文件，校验 SHA-256 后改名）。
func copyObject(ctx context.Context, st files.Store, k files.ObjectKey, path string) (int64, error) {
	rc, err := st.Open(ctx, k)
	if err != nil {
		return 0, fmt.Errorf("读取导出文件: %w", err)
	}
	defer rc.Close()
	tmp, err := os.CreateTemp(filepath.Dir(path), ".zeokeel-export-*")
	if err != nil {
		return 0, fmt.Errorf("创建输出文件: %w", err)
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), rc)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, fmt.Errorf("写入输出文件: %w", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != k.SHA256 {
		return 0, fmt.Errorf("导出文件的 SHA-256 与任务结果不一致")
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return 0, fmt.Errorf("写入输出文件: %w", err)
	}
	return n, nil
}

// writeFileAtomic 先写同目录临时文件再改名，避免留下不完整的导出包。
func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".zeokeel-export-*")
	if err != nil {
		return fmt.Errorf("创建输出文件: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("写入输出文件: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("写入输出文件: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("写入输出文件: %w", err)
	}
	return nil
}

// cliUserID 按用户名查找用户。
func cliUserID(ctx context.Context, db store.Beginner, username string) (uuid.UUID, error) {
	var id uuid.UUID
	err := readOnlyPlatform(ctx, db, func(ctx context.Context, tx pgx.Tx) error {
		// 用户名按小写保存（与登录相同的规范化）。
		return tx.QueryRow(ctx, `SELECT id FROM platform.users WHERE username = $1`, strings.ToLower(strings.TrimSpace(username))).Scan(&id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, fmt.Errorf("用户 %s 不存在", username)
	}
	return id, err
}

// runAppImport 实现 zeokeel app import：以 --admin 指定的用户执行 platform.app.import（content 为只含 DSL 的 v1 包，同一份校验、
// 改写与审计），登记应用并入队建库任务。v2 导出包另暂存到新应用的附件存储并入队 app.import_data（建库完成后导入数据与附件，
// 与能力导入共用同一导入函数）。任务由运行中的 worker 执行，CLI 打印任务 ID 后返回。key 为空时使用导出包中的应用 key。
// --admin（必填）的用户由建库任务绑定为新应用的管理员（rol_admin）。
func runAppImport(ctx context.Context, d *deps, g *globalFlags, file, key, admin string) error {
	if admin == "" { // 否则导入的应用没有管理员，没人能访问
		return fmt.Errorf("必须用 --admin <用户名> 指定新应用的管理员")
	}
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("读取导出包: %w", err)
	}
	defer f.Close()
	br := bufio.NewReader(f)
	head, _ := br.Peek(4)
	v2 := bundle.IsV2(head)
	var b *bundle.Bundle
	var raw []byte
	if v2 {
		r, err := bundle.NewReader(br)
		if err != nil {
			return err
		}
		m, src, err := r.ReadHead()
		r.Close()
		if err != nil {
			return err
		}
		b = m.Bundle(src)
		if raw, err = bundle.Encode(b); err != nil {
			return err
		}
	} else {
		if raw, err = io.ReadAll(io.LimitReader(br, bundle.MaxBytes+1)); err != nil {
			return fmt.Errorf("读取导出包: %w", err)
		}
		if b, err = bundle.Decode(raw); err != nil {
			return err
		}
	}
	if key == "" {
		key = b.App.Key
	}
	name := b.App.Name
	if name == "" {
		name = key
	}
	return withCLIPools(ctx, d, g, "cli-app-import", func(ctx context.Context, cfg *config.Config, p *store.Pools) error {
		group, err := readAPIGroup(ctx, p.Runtime)
		if err != nil {
			return err
		}
		user, err := cliUserID(ctx, p.Runtime, admin)
		if err != nil {
			return err
		}
		var st files.Store
		if v2 {
			if st, err = openFileStore(cfg, cfg.Files.Backend); err != nil {
				return err
			}
		}
		res, err := cliCall(ctx, p, group, user, "platform.app.import", map[string]any{"key": key, "name": name, "content": string(raw)})
		if err != nil {
			return err
		}
		fmt.Fprintf(d.stdout, "已登记应用 %s（来自 %s 的应用 %s），建库任务 %v 已入队\n", key, b.APIGroup, b.App.Key, res["jobId"])
		if v2 {
			sha, size, err := hashFile(f)
			if err != nil {
				return err
			}
			if err := st.Put(ctx, files.ObjectKey{App: key, SHA256: sha}, f, size); err != nil {
				return fmt.Errorf("暂存导出包: %w", err)
			}
			var id uuid.UUID
			err = store.InTx(ctx, p.Runtime, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")}, func(ctx context.Context, tx pgx.Tx) error {
				id, err = enqueueImportData(ctx, tx, importDataPayload{App: key, CreatedBy: user, Blob: sha})
				return err
			})
			if err != nil {
				return err
			}
			fmt.Fprintf(d.stdout, "数据导入任务 %s 已入队：建库完成后导入数据与附件\n", id)
		}
		fmt.Fprintln(d.stdout, "任务由运行中的 zeokeel serve（worker）执行，完成后应用状态变为 active；可用 platform.job.get 查看进度")
		return nil
	})
}

// hashFile 计算文件的 SHA-256 与长度，并把读取位置移回开头。
func hashFile(f *os.File) (string, int64, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("读取导出包: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
