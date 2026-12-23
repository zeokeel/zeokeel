// Package plancheck 检查平台具名 SQL 的执行计划（ADR-526）：把 internal/ 下全部 "-- name:" 语句在禁用顺序扫描的库上
// 逐条 EXPLAIN (GENERIC_PLAN)，会随运营时间增长的表上出现顺序扫描（没有可用索引）就失败。
package plancheck

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/schema/sysdb"
	"github.com/zeokeel/zeokeel/internal/store"
	"github.com/zeokeel/zeokeel/internal/store/sqlfile"
	"github.com/zeokeel/zeokeel/internal/store/storetest"
)

// smallTables 是行数与运营时间无关（配置、目录、字典类）的表：顺序扫描可以接受。
// 键为 "<schema>.<表>"；应用系统表写作 "sys.<表>"。
var smallTables = map[string]string{ // bounded: 固定清单
	"platform.setting":                   "站点设置",
	"platform.idp":                       "身份提供方配置",
	"platform.signing_key":               "签名密钥（个位数）",
	"platform.data_key":                  "数据密钥（个位数）",
	"platform.instance":                  "实例心跳（实例数）",
	"platform.schema_migration":          "迁移记录",
	"platform.connector_option":          "连接器选项",
	"platform.connector_package":         "连接器包",
	"platform.enterprise_app_credential": "企业应用凭据",
	"platform.ai_channel":                "模型渠道",
	"platform.ai_model":                  "模型清单",
	"platform.model_price":               "模型价格",
	"platform.schedule_state":            "调度状态（每个定时项一行）",
	"platform.department":                "部门（组织规模）",
	"platform.calendar":                  "工作日历",
	"platform.mcp_server":                "MCP 服务器登记",
	"platform.fed_server":                "联邦服务器登记",
	"platform.skill":                     "技能",
	"platform.kb":                        "知识库",
	"platform.app":                       "应用",
	"platform.role":                      "平台角色",
	"platform.calendar_day":              "工作日历的日期（按年维护）",
	"platform.position":                  "岗位",
	"platform.handover":                  "离职交接（离职人数）",
	"platform.approval_delegate":         "审批代理（每人至多几条）",
	// 与员工人数成正比、不随运营时间增长的表（每人至多几行）
	"platform.user_runtime":         "每人的助理电脑运行时",
	"platform.agent_profile":        "每人一行",
	"platform.agent_memory":         "每人的记忆条目（有上限）",
	"platform.agent_routine":        "每人至多 20 个定时任务",
	"platform.agent_wechat_binding": "每人的微信绑定",
	"platform.browser_presence":     "每人的浏览器设备",
	"platform.browser_pairing":      "进行中的设备配对",
	"platform.runtime_uid":          "每人一个 uid",
	"sys.current_state":             "单行",
	"sys.schema_snapshot":           "快照（发布次数）",
	"sys.dsl_version":               "DSL 版本（发布次数）",
	"sys.counter":                   "自动编号计数器",
	"sys.webhook_state":             "Webhook 状态（每个 Webhook 一行）",
	"sys.dsl_resource":              "DSL 资源",
	"sys.saved_view":                "保存的视图",
	"sys.secret":                    "应用密钥",
}

// allowed 是已知、按设计扫描大表的语句（"<文件相对路径>#<名称>" → 原因），只能附原因加入。
var allowed = map[string]string{ // bounded: 固定清单
	"workflow/queries.sql#instance_all":            "只在测试中使用",
	"authz/roles.sql#admin_holder_exists":          "按部门授予的管理员是否有人：OR 条件跨 user_department，员工数规模",
	"authz/roles.sql#affected_users":               "角色变更影响人数预览：员工数规模，只在管理员操作时执行",
	"platform/agent_connector.sql#platform_admins": "列出平台管理员：员工数规模",
}

var placeholder = regexp.MustCompile(`\{\{[a-z_]+\}\}`)

type plan struct {
	NodeType  string `json:"Node Type"`
	Relation  string `json:"Relation Name"`
	Schema    string `json:"Schema"`
	IndexName string `json:"Index Name"`
	IndexCond string `json:"Index Cond"`
	Filter    string `json:"Filter"`
	Plans     []plan `json:"Plans"`
}

// seqScans 收集没有用上索引条件的扫描：顺序扫描；以及用普通（非部分）索引、没有索引条件、只靠过滤、上层也没有 LIMIT
// 的索引扫描（表上有别的索引时，规划器会用 "把整个索引扫一遍再过滤" 代替被禁用的顺序扫描）。部分索引只含满足谓词的行，
// 整个扫一遍的量受谓词限制（例如只含运行中的任务），不算。
func seqScans(p plan, limited bool, partial map[string]bool, out *[]string) {
	switch p.NodeType {
	case "Seq Scan":
		*out = append(*out, p.Schema+"."+p.Relation)
	case "Index Scan", "Index Only Scan":
		if p.IndexCond == "" && p.Filter != "" && !limited && !partial[p.Schema+"."+p.IndexName] {
			*out = append(*out, p.Schema+"."+p.Relation)
		}
	case "Limit":
		limited = true
	}
	for _, c := range p.Plans {
		seqScans(c, limited, partial, out)
	}
}

func TestNamedQueriesUseIndexes(t *testing.T) {
	if testing.Short() {
		t.Skip("集成测试")
	}
	env := storetest.New(t)
	key := env.NewApp(t)
	names, _ := store.AppNamesFor(key)
	ctx := context.Background()
	if err := store.MigratorTx(ctx, env.Migrator, store.MigratorTxOptions{Role: names.OwnerRole}, func(ctx context.Context, tx pgx.Tx) error {
		return sysdb.CreateSystemTables(ctx, tx, key, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, env.SuperuserDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)

	// 部分索引（pg_index.indpred 非空）
	partial := map[string]bool{}
	rows, err := conn.Query(ctx, `SELECT n.nspname || '.' || c.relname FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace WHERE i.indpred IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	pn, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range pn {
		partial[n] = true
	}

	root := filepath.Join("..", "..", "internal")
	type stmt struct{ id, sql string }
	var stmts []stmt
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".sql") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for name, sql := range sqlfile.ParseWith(string(b), sqlfile.Options{StripComments: true, TrimSemicolon: true}) {
			stmts = append(stmts, stmt{id: filepath.ToSlash(rel) + "#" + name, sql: sql})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(stmts, func(i, j int) bool { return stmts[i].id < stmts[j].id })

	var bad []string
	explained, skipped := 0, 0
	for _, s := range stmts {
		sql := strings.NewReplacer("{{sys}}", pgx.Identifier{names.SysSchema}.Sanitize(), "{{rw}}", pgx.Identifier{names.RWRole}.Sanitize()).Replace(s.sql)
		up := strings.ToUpper(strings.TrimSpace(sql))
		if placeholder.MatchString(sql) || strings.Contains(sql, ";") ||
			!(strings.HasPrefix(up, "SELECT") || strings.HasPrefix(up, "WITH") || strings.HasPrefix(up, "UPDATE") ||
				strings.HasPrefix(up, "DELETE") || strings.HasPrefix(up, "INSERT")) {
			skipped++
			continue
		}
		// 简单查询协议原样发送（$n 由 GENERIC_PLAN 处理，pgx 不做参数检查）；事务结束即回滚 SET LOCAL。
		res, err := conn.PgConn().Exec(ctx, "BEGIN; SET LOCAL enable_seqscan = off; EXPLAIN (GENERIC_PLAN, VERBOSE, FORMAT JSON) "+sql+"; ROLLBACK").ReadAll()
		if err != nil {
			_, _ = conn.PgConn().Exec(ctx, "ROLLBACK").ReadAll()
			skipped++
			t.Logf("跳过 %s：%v", s.id, err)
			continue
		}
		if len(res) < 3 || len(res[2].Rows) == 0 {
			t.Fatalf("%s：没有执行计划", s.id)
		}
		raw := res[2].Rows[0][0]
		explained++
		var out []struct {
			Plan plan `json:"Plan"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || len(out) == 0 {
			t.Fatalf("%s：解析执行计划: %v", s.id, err)
		}
		var scans []string
		seqScans(out[0].Plan, false, partial, &scans)
		for _, rel := range scans {
			k := rel
			if strings.HasPrefix(rel, names.SysSchema+".") {
				k = "sys." + strings.TrimPrefix(rel, names.SysSchema+".")
			}
			if strings.HasPrefix(k, "pg_catalog.") {
				continue // 系统目录
			}
			if _, ok := smallTables[k]; ok {
				continue
			}
			if _, ok := allowed[s.id]; ok {
				continue
			}
			bad = append(bad, fmt.Sprintf("%s：未用索引条件扫描 %s", s.id, k))
		}
	}
	t.Logf("已检查 %d 条语句，跳过 %d 条", explained, skipped)
	if explained < 300 {
		t.Errorf("检查的语句过少（%d），解析规则可能失效", explained)
	}
	for _, b := range bad {
		t.Error(b)
	}
}
