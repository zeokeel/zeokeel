// Command zeokeel-call 是沙箱内脚本调用平台能力的客户端（规格 20.3.11）。
//
// 投放到沙箱 rootfs 的 /usr/local/bin/zeokeel-call（由部署 rootfs 打包时从本目录构建静态二进制；
// 见 deploy/rootfs/README.md）。协议与 internal/sandbox/bridge.go 一致：向 /run/zeokeel/bridge.sock
// （或 /run/zeokeel/<task_id>.sock）发送单行 JSON：
//
//	{"token":"...","capability":"crm.customer.create","input":{...}}
//
// 读取单行 JSON 响应：成功 {"ok":true,"result":...}；失败 {"ok":false,"error":{"code":"forbidden","message":"..."}}。
// token 从 /run/zeokeel/token 读取（0600，属主 host_uid）；客户端绝不把 token 打到输出/错误里。
//
// 用法：
//
//	zeokeel-call <capability> [json-args]
//	zeokeel-call --socket /run/zeokeel/bridge.sock --token-file /run/zeokeel/token <capability> [json-args]
//
// 退出码：0 成功；2 参数/输入 JSON 非法；3 forbidden；4 not_found；5 conflict（如任务已终态）；
// 6 unavailable（桥未接入/无法读取 token/连接失败）；7 unauthenticated；1 其它错误。
// 错误信息输出到 stderr（业务化：`zeokeel-call: <code>: <message>`），结果 JSON 输出到 stdout。
//
// 环境变量（可选，主要用于部署/测试覆盖默认路径）：
//
//	ZEOKEEL_BRIDGE_DIR        桥目录（默认 /run/zeokeel；socket 与 token 默认在此目录下）
//	ZEOKEEL_BRIDGE_SOCKET     覆盖 socket 路径（默认 <dir>/bridge.sock，不存在时自动扫描 <dir>/*.sock 唯一一个）
//	ZEOKEEL_BRIDGE_TOKEN_FILE 覆盖 token 文件路径（默认 <dir>/token）
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	defaultBridgeDir = "/run/zeokeel"
	defaultSocket    = "/run/zeokeel/bridge.sock"
	defaultTokenFile = "/run/zeokeel/token"

	// callTimeout 是整次桥调用的客户端超时（服务端单次调用默认 30s；留出余量）。
	callTimeout = 40 * time.Second
	// maxInputBytes 限制单次调用参数大小（服务端请求上限 1MB；留出 JSON 包装余量）。
	maxInputBytes = 900 << 10
	// maxResponseBytes 限制响应读取大小（防止异常服务端撑爆内存；与桥输出上限对齐留余量）。
	maxResponseBytes = 16 << 20
)

// bridgeRequest / bridgeResponse 与 internal/sandbox/bridge.go 的线上协议一致（单行 JSON）。
type bridgeRequest struct {
	Token      string          `json:"token"`
	Capability string          `json:"capability"`
	Input      json.RawMessage `json:"input,omitempty"`
}

type bridgeResponse struct {
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func main() {
	os.Exit(runCall(os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

// runCall 是客户端可测试入口：返回进程退出码；不直接调用 os.Exit（便于单测）。
func runCall(args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("zeokeel-call", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socketFlag := fs.String("socket", "", "桥 socket 路径（默认 "+defaultSocket+"；可用 ZEOKEEL_BRIDGE_SOCKET 覆盖）")
	tokenFlag := fs.String("token-file", "", "桥 token 文件（默认 "+defaultTokenFile+"；可用 ZEOKEEL_BRIDGE_TOKEN_FILE 覆盖）")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "用法: zeokeel-call [--socket 路径] [--token-file 路径] <capability> [json 参数]\n")
		fmt.Fprintf(stderr, "  在 Agent 任务卡沙箱内经桥调用平台能力（权限=任务卡 allowedCaps；token 从 /run/zeokeel/token 读取）。\n")
		fmt.Fprintf(stderr, "  示例: zeokeel-call crm.customer.create '{\"name\":\"张三\"}'\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	rest := fs.Args()
	if len(rest) < 1 || len(rest) > 2 {
		fs.Usage()
		return 2
	}
	capability := strings.TrimSpace(rest[0])
	if capability == "" {
		fmt.Fprintln(stderr, "zeokeel-call: invalid_input: capability 不能为空")
		return 2
	}
	input := json.RawMessage(`{}`)
	if len(rest) == 2 {
		raw := strings.TrimSpace(rest[1])
		if raw == "" {
			raw = "{}"
		}
		if len(raw) > maxInputBytes {
			fmt.Fprintf(stderr, "zeokeel-call: invalid_input: 参数 JSON 过大（%d 字节，上限 %d）\n", len(raw), maxInputBytes)
			return 2
		}
		if !json.Valid([]byte(raw)) {
			fmt.Fprintln(stderr, "zeokeel-call: invalid_input: 参数不是合法 JSON（示例：'{\"name\":\"张三\"}'）")
			return 2
		}
		input = json.RawMessage(raw)
	}

	dir := strings.TrimSpace(getenv("ZEOKEEL_BRIDGE_DIR"))
	if dir == "" {
		dir = defaultBridgeDir
	}
	tokenFile := strings.TrimSpace(*tokenFlag)
	if tokenFile == "" {
		tokenFile = strings.TrimSpace(getenv("ZEOKEEL_BRIDGE_TOKEN_FILE"))
	}
	if tokenFile == "" {
		tokenFile = filepath.Join(dir, "token")
	}
	token, err := readToken(tokenFile)
	if err != nil {
		fmt.Fprintf(stderr, "zeokeel-call: unavailable: 无法读取桥 token（%s）：%v；当前命令可能未在 Agent 任务卡沙箱内执行，或桥未注入\n", tokenFile, err)
		return 6
	}
	socket, err := resolveSocket(strings.TrimSpace(*socketFlag), strings.TrimSpace(getenv("ZEOKEEL_BRIDGE_SOCKET")), dir)
	if err != nil {
		fmt.Fprintf(stderr, "zeokeel-call: unavailable: %v；当前命令可能未在 Agent 任务卡沙箱内执行，或桥未注入\n", err)
		return 6
	}

	reqBody, err := json.Marshal(bridgeRequest{Token: token, Capability: capability, Input: input})
	if err != nil {
		fmt.Fprintln(stderr, "zeokeel-call: invalid_input: 编码请求失败")
		return 2
	}
	conn, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		fmt.Fprintf(stderr, "zeokeel-call: unavailable: 无法连接沙箱桥（%s）：%v\n", socket, err)
		return 6
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(callTimeout))
	if _, err := conn.Write(append(reqBody, '\n')); err != nil {
		fmt.Fprintf(stderr, "zeokeel-call: unavailable: 发送桥请求失败：%v\n", err)
		return 6
	}
	var resp bridgeResponse
	dec := json.NewDecoder(io.LimitReader(conn, maxResponseBytes))
	if err := dec.Decode(&resp); err != nil {
		fmt.Fprintf(stderr, "zeokeel-call: unavailable: 读取桥响应失败：%v\n", err)
		return 6
	}
	if !resp.OK {
		code, msg := "internal", "桥调用失败"
		if resp.Error != nil {
			if resp.Error.Code != "" {
				code = resp.Error.Code
			}
			if resp.Error.Message != "" {
				msg = resp.Error.Message
			}
		}
		fmt.Fprintf(stderr, "zeokeel-call: %s: %s\n", code, msg)
		return exitCodeFor(code)
	}
	if len(resp.Result) == 0 {
		fmt.Fprintln(stdout, "null")
		return 0
	}
	fmt.Fprintln(stdout, string(resp.Result))
	return 0
}

// readToken 读取 token 文件并去除首尾空白；不允许空 token。
func readToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	tok := strings.TrimSpace(string(b))
	if tok == "" {
		return "", fmt.Errorf("token 文件为空")
	}
	return tok, nil
}

// resolveSocket 解析桥 socket 路径：显式 --socket > ZEOKEEL_BRIDGE_SOCKET > <dir>/bridge.sock >
// <dir>/*.sock 中唯一一个（兼容只挂载了 <task_id>.sock 而未建 bridge.sock 链接的沙箱）。
// 显式指定的路径不存在时直接报错（不猜测）。
func resolveSocket(flagVal, envVal, dir string) (string, error) {
	if flagVal != "" {
		if _, err := os.Stat(flagVal); err != nil {
			return "", fmt.Errorf("桥 socket 不存在（--socket %s）：%v", flagVal, err)
		}
		return flagVal, nil
	}
	if envVal != "" {
		if _, err := os.Stat(envVal); err != nil {
			return "", fmt.Errorf("桥 socket 不存在（ZEOKEEL_BRIDGE_SOCKET=%s）：%v", envVal, err)
		}
		return envVal, nil
	}
	link := filepath.Join(dir, "bridge.sock")
	if fi, err := os.Stat(link); err == nil && fi.Mode()&os.ModeSocket != 0 {
		return link, nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("桥目录 %s 不可读：%v", dir, err)
	}
	var socks []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".sock") && e.Type()&os.ModeSocket != 0 {
			socks = append(socks, filepath.Join(dir, e.Name()))
		}
	}
	sort.Strings(socks)
	switch len(socks) {
	case 0:
		return "", fmt.Errorf("桥 socket 不存在（未找到 %s 或 %s/*.sock）", link, dir)
	case 1:
		return socks[0], nil
	default:
		return "", fmt.Errorf("找到多个桥 socket（%s），请用 --socket 或 ZEOKEEL_BRIDGE_SOCKET 指定", strings.Join(socks, "、"))
	}
}

// exitCodeFor 把桥错误码映射为业务化退出码（非 0；便于脚本按类别处理）。
func exitCodeFor(code string) int {
	switch code {
	case "invalid_input":
		return 2
	case "forbidden":
		return 3
	case "not_found":
		return 4
	case "conflict":
		return 5
	case "unavailable":
		return 6
	case "unauthenticated":
		return 7
	default:
		return 1
	}
}
