package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/zeokeel/zeokeel/internal/auth"
	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/oauth"
	"github.com/zeokeel/zeokeel/internal/store"
)

// dekPlatformSecrets 是加密平台密钥类数据（OAuth 签名私钥、TOTP 种子、IdP 密钥、密钥类设置与应用密钥）的 DEK（第 4.4 节）。
const (
	dekPlatformSecrets     = "dek_platform_secrets"
	dekPlatformSecretsPurp = "platform_secrets"
)

type initOptions struct {
	apiGroup, adminUsername, adminPasswordFile, migratorPasswordFile, runtimePasswordFile string
	admin                                                                                 adminConnFlags
}

func newInitCmd(d *deps, g *globalFlags) *cobra.Command {
	var o initOptions
	c := &cobra.Command{
		Use:   "init --api-group <域名>",
		Short: "首次安装：创建角色、schema、平台表、种子数据与首个管理员（第 15.3.2 节）",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireFlag("api-group", o.apiGroup); err != nil {
				return err
			}
			if err := validateAPIGroup(o.apiGroup); err != nil {
				return err
			}
			if err := o.admin.validate(); err != nil {
				return err
			}
			cfg, err := config.Load(config.Options{File: g.configFile, DefaultPath: d.defaultConfigPath, Environ: d.env()})
			if err != nil {
				return err
			}
			return runInit(cmd.Context(), d, cfg, o)
		},
	}
	f := c.Flags()
	f.StringVar(&o.apiGroup, "api-group", "", "API 组名（必填，初始化后不可修改，如 paas.example.com）")
	o.admin.register(c)
	f.StringVar(&o.adminUsername, "admin-username", "", "首个平台管理员的用户名（不指定时交互输入）")
	f.StringVar(&o.adminPasswordFile, "admin-password-file", "", "首个平台管理员的密码文件（不指定时交互输入）")
	f.StringVar(&o.migratorPasswordFile, "migrator-password-file", "", "把 zeokeel_migrator 的随机密码写入该文件（不指定时输出到终端，只显示一次）")
	f.StringVar(&o.runtimePasswordFile, "runtime-password-file", "", "把 zeokeel_runtime 的随机密码写入该文件（不指定时输出到终端，只显示一次）")
	return c
}

// kekRing 按配置加载 KEK（kek_file 视为版本 1）。
func kekRing(cfg *config.Config) (*crypto.KEKRing, error) {
	var files []crypto.KEKFile
	for _, k := range cfg.Security.KEKVersions() {
		files = append(files, crypto.KEKFile{Version: k.Version, File: k.File})
	}
	return crypto.LoadKEKRing(files)
}

// runInit 执行第 15.3.2 节第 4 步：密钥材料在本进程生成，数据库部分由 store.Bootstrap 在一个事务中完成。
func runInit(ctx context.Context, d *deps, cfg *config.Config, o initOptions) error {
	in := d.stdin
	if in == nil {
		in = os.Stdin
	}
	r := bufio.NewReader(in)
	username := o.adminUsername
	if username == "" {
		v, err := prompt(r, d.stderr, "首个平台管理员用户名：")
		if err != nil {
			return err
		}
		username = v
	}
	var password string
	if o.adminPasswordFile != "" {
		v, err := config.ReadSecretFile(o.adminPasswordFile)
		if err != nil {
			return fmt.Errorf("读取管理员密码文件: %w", err)
		}
		password = v
	} else {
		v, err := promptSecret(in, r, d.stderr, "首个平台管理员密码：")
		if err != nil {
			return err
		}
		password = v
	}
	admin, err := auth.NewFirstAdmin(username, username, "", password)
	if err != nil {
		return err
	}

	// 第 4.4 节：平台签名密钥与加密平台密钥的 DEK，用配置中的 KEK（最大版本）加密。
	ring, err := kekRing(cfg)
	if err != nil {
		return err
	}
	hmacRec, _, err := ring.GenerateDataKey(crypto.PlatformHMACKeyID, crypto.PlatformHMACPurpose)
	if err != nil {
		return err
	}
	secRec, secDEK, err := ring.GenerateDataKey(dekPlatformSecrets, dekPlatformSecretsPurp)
	if err != nil {
		return err
	}
	kr := crypto.NewKeyring()
	if err := kr.Add(secRec.ID, secDEK); err != nil {
		return err
	}
	sk, err := oauth.GenerateSigningKey(kr, dekPlatformSecrets)
	if err != nil {
		return err
	}

	cc, err := o.admin.connConfig(in, r, d.stderr, isInteractive(in))
	if err != nil {
		return err
	}
	conn, err := pgx.ConnectConfig(ctx, cc)
	if err != nil {
		return fmt.Errorf("以 zeokeel_admin 连接数据库: %w", err)
	}
	defer conn.Close(context.Background())
	res, err := store.Bootstrap(ctx, conn, store.BootstrapOptions{
		APIGroup:    o.apiGroup,
		Admin:       admin,
		DataKeys:    []store.DataKey{toStoreKey(hmacRec), toStoreKey(secRec)},
		SigningKeys: []store.SigningKey{sk},
		Seed:        oauth.SeedFirstPartyClient,
	})
	if err != nil {
		return err
	}
	if err := printPasswords(d.stdout, initPasswords{Migrator: res.MigratorPassword, Runtime: res.RuntimePassword},
		o.migratorPasswordFile, o.runtimePasswordFile); err != nil {
		return err
	}
	fmt.Fprintf(d.stdout, "初始化完成：deployment_id=%s，平台库结构版本 %d，管理员 %s\n", res.DeploymentID, res.SchemaVersion, admin.Username)
	return nil
}

func toStoreKey(r crypto.DataKeyRecord) store.DataKey {
	return store.DataKey{ID: r.ID, Purpose: r.Purpose, Ciphertext: r.Ciphertext, KEKVersion: r.KEKVersion}
}

func prompt(r *bufio.Reader, w io.Writer, label string) (string, error) {
	fmt.Fprint(w, label)
	line, err := r.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && line != "") {
		return "", fmt.Errorf("读取输入: %w", err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// terminalFD 返回输入对应的文件描述符及其是否为终端；测试可替换。
var terminalFD = func(in io.Reader) (int, bool) {
	f, ok := in.(*os.File)
	if !ok {
		return 0, false
	}
	fd := int(f.Fd())
	return fd, term.IsTerminal(fd)
}

// readPassword 从终端不回显地读取一行；测试可替换。
var readPassword = term.ReadPassword

// promptSecret 读取密码：输入为终端时不回显（第 15.2 节交互输入），
// 否则（管道、测试注入）与 prompt 相同按行读取。in 是 r 的底层输入。
func promptSecret(in io.Reader, r *bufio.Reader, w io.Writer, label string) (string, error) {
	fd, tty := terminalFD(in)
	if !tty || r.Buffered() > 0 {
		return prompt(r, w, label)
	}
	fmt.Fprint(w, label)
	b, err := readPassword(fd)
	fmt.Fprintln(w)
	if err != nil {
		return "", fmt.Errorf("读取输入: %w", err)
	}
	return string(b), nil
}

type initPasswords struct {
	Migrator, Runtime string
}

// printPasswords 把密码写入指定文件（0600），未指定文件的密码输出到 w（只显示一次，第 15.3.2 节第 7 步）。
func printPasswords(w io.Writer, pw initPasswords, migratorFile, runtimeFile string) error {
	for _, it := range []struct{ role, pw, file string }{
		{store.RoleMigrator, pw.Migrator, migratorFile},
		{store.RoleRuntime, pw.Runtime, runtimeFile},
	} {
		if it.file != "" {
			if err := os.WriteFile(it.file, []byte(it.pw+"\n"), 0o600); err != nil {
				return fmt.Errorf("写入 %s 的密码文件: %w", it.role, err)
			}
			fmt.Fprintf(w, "%s 的密码已写入 %s\n", it.role, it.file)
			continue
		}
		fmt.Fprintf(w, "%s 的密码（只显示一次）：%s\n", it.role, it.pw)
	}
	return nil
}

// adminConnFlags 是以 zeokeel_admin 连接的命令（init、upgrade、user reset-password）共用的参数（第 15.2 节）：
// --admin-url 不得包含密码，密码来自 --admin-db-password-file 或终端交互输入。
type adminConnFlags struct {
	url, passwordFile string
}

func (a *adminConnFlags) register(c *cobra.Command) {
	c.Flags().StringVar(&a.url, "admin-url", "", "zeokeel_admin 的连接地址（必填，不得包含密码）")
	c.Flags().StringVar(&a.passwordFile, "admin-db-password-file", "", "zeokeel_admin 的数据库密码文件（不指定时交互输入）")
}

// validate 在连接前检查参数（不读取密码）。
func (a *adminConnFlags) validate() error {
	if a.url == "" {
		return errors.New("缺少必填参数 --admin-url（zeokeel_admin 的连接地址）")
	}
	_, err := adminConnConfig(a.url, "")
	return err
}

// connConfig 读取密码并返回连接配置；in 是 r 的底层输入，用于判断是否为终端。
func (a *adminConnFlags) connConfig(in io.Reader, r *bufio.Reader, w io.Writer, interactive bool) (*pgx.ConnConfig, error) {
	pw, err := adminDBPassword(a.passwordFile, in, r, w, interactive)
	if err != nil {
		return nil, err
	}
	return adminConnConfig(a.url, pw)
}

// adminConnConfig 解析 --admin-url 并填入密码；连接地址中不得包含密码（第 15.2 节）。
func adminConnConfig(adminURL, password string) (*pgx.ConnConfig, error) {
	if u, err := url.Parse(adminURL); err == nil && u.User != nil {
		if _, has := u.User.Password(); has {
			return nil, errors.New("--admin-url 不得包含密码：请用 --admin-db-password-file 提供或交互输入")
		}
	}
	cc, err := pgx.ParseConfig(adminURL)
	if err != nil {
		return nil, fmt.Errorf("解析 --admin-url: %w", err)
	}
	if cc.Password != "" && password == "" {
		return nil, errors.New("--admin-url 不得包含密码：请用 --admin-db-password-file 提供或交互输入")
	}
	cc.Password = password
	return cc, nil
}

// adminDBPassword 读取 zeokeel_admin 的数据库密码：密码文件，或在交互终端中输入。
func adminDBPassword(file string, in io.Reader, r *bufio.Reader, w io.Writer, interactive bool) (string, error) {
	if file != "" {
		v, err := config.ReadSecretFile(file)
		if err != nil {
			return "", fmt.Errorf("读取 zeokeel_admin 密码文件: %w", err)
		}
		return v, nil
	}
	if !interactive {
		return "", errors.New("非交互环境需要 --admin-db-password-file（zeokeel_admin 的数据库密码）")
	}
	return promptSecret(in, r, w, "zeokeel_admin 数据库密码：")
}

// isInteractive 报告输入是否为终端；测试注入的非文件输入视为交互。
func isInteractive(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return true
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
