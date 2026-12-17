package browser

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// memPairings 是共享连接码存储的内存实现（模拟平台库，ADR-294）。
type memPairings struct {
	mu    sync.Mutex
	codes map[[32]byte]struct {
		user uuid.UUID
		exp  time.Time
	}
	cleared int
}

func newMemPairings() *memPairings {
	return &memPairings{codes: map[[32]byte]struct {
		user uuid.UUID
		exp  time.Time
	}{}}
}

func (m *memPairings) SavePairing(_ context.Context, hash [32]byte, user uuid.UUID, exp time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.codes {
		if v.user == user {
			delete(m.codes, k)
		}
	}
	m.codes[hash] = struct {
		user uuid.UUID
		exp  time.Time
	}{user, exp}
	return nil
}

func (m *memPairings) TakePairing(_ context.Context, hash [32]byte) (uuid.UUID, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.codes[hash]
	if !ok {
		return uuid.Nil, time.Time{}, ErrPairingNotFound
	}
	delete(m.codes, hash)
	return v.user, v.exp, nil
}

func (m *memPairings) ClearPairings(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes = map[[32]byte]struct {
		user uuid.UUID
		exp  time.Time
	}{}
	m.cleared++
	return nil
}

// memPresence 记录最近一次同步的在线连接。
type memPresence struct {
	mu       sync.Mutex
	instance string
	conns    []Connection
	syncs    int
}

func (p *memPresence) SyncPresence(_ context.Context, instance string, conns []Connection, _ time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.instance, p.conns = instance, append([]Connection(nil), conns...)
	p.syncs++
	return nil
}

func (p *memPresence) snapshot() (string, []Connection) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.instance, append([]Connection(nil), p.conns...)
}

// ADR-294：连接码存共享存储（只存哈希），任一实例生成、任一实例兑换；关闭浏览器连接时清空。
func TestSharedPairingStore(t *testing.T) {
	pairs := newMemPairings()
	envA, devs := newDeviceEnv(t, func(o *Options) { o.Pairings = pairs })
	p, err := envA.bridge.StartPairing(context.Background(), envA.user)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := pairs.codes[sha256.Sum256([]byte(normalizePairingCode(p.Code)))]; !ok || len(pairs.codes) != 1 {
		t.Fatalf("连接码应只以哈希写入共享存储: %+v", pairs.codes)
	}
	// 另一实例（同一共享存储与设备表）兑换
	envB := newBridgeEnv(t, func(o *Options) { o.Devices = devs; o.Pairings = pairs })
	ext := envB.dial("")
	ext.send(map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": p.Code,
		"device": map[string]any{"name": "Edge", "browser": "edge", "version": "0.2.0"}})
	ext.expectType("paired", 2*time.Second)
	ext.expectType("auth_ok", 2*time.Second)
	if len(pairs.codes) != 0 {
		t.Fatal("兑换后应删除")
	}
	// 再用一次失败
	ext2 := envA.dial("")
	ext2.send(map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": p.Code,
		"device": map[string]any{"name": "x", "browser": "chrome", "version": "0.2.0"}})
	if m := ext2.expectType("auth_error", 2*time.Second); !strings.Contains(m["message"].(string), "连接码") {
		t.Fatalf("auth_error: %v", m)
	}
	// 过期的码
	_ = pairs.SavePairing(context.Background(), sha256.Sum256([]byte("ABCDEFGH")), envA.user, time.Now().Add(-time.Second))
	ext3 := envA.dial("")
	ext3.send(map[string]any{"type": "pair", "protocol": ProtocolVersion, "code": "ABCD-EFGH",
		"device": map[string]any{"name": "x", "browser": "chrome", "version": "0.2.0"}})
	if m := ext3.expectType("auth_error", 2*time.Second); !strings.Contains(m["message"].(string), "过期") {
		t.Fatalf("过期: %v", m)
	}
	envA.bridge.SetEnabled(false)
	if pairs.cleared == 0 {
		t.Fatal("关闭浏览器连接应清空共享连接码")
	}
}

// ADR-294：在线连接同步到共享存储（连接、断开、定时心跳），带本实例标识。
func TestSharedPresenceSync(t *testing.T) {
	pres := &memPresence{}
	env, _ := newDeviceEnv(t, func(o *Options) {
		o.Presence = pres
		o.InstanceID = "inst-a"
		o.CleanupInterval = 50 * time.Millisecond
	})
	ext, devID, _ := env.pairDevice("")
	waitFor(t, 2*time.Second, "连接写入共享在线状态", func() bool {
		inst, cs := pres.snapshot()
		return inst == "inst-a" && len(cs) == 1 && cs[0].DeviceID.String() == devID && cs[0].UserID == env.user
	})
	if !env.bridge.HasSession(env.bridge.Connections(env.user)[0].SessionID) {
		t.Fatal("HasSession 应识别本实例的会话")
	}
	if env.bridge.HasSession("nope") {
		t.Fatal("未知会话")
	}
	n := pres.syncs
	waitFor(t, 2*time.Second, "定时心跳", func() bool { pres.mu.Lock(); defer pres.mu.Unlock(); return pres.syncs > n+1 })
	_ = ext.conn.Close()
	waitFor(t, 2*time.Second, "断开后从共享在线状态移除", func() bool { _, cs := pres.snapshot(); return len(cs) == 0 })
}

// ADR-293：调用方已取得员工对该站点的授权（Granted）时不再询问，只写域级授权审计（reason = task_grant）。
func TestEvaluatePreGranted(t *testing.T) {
	log := &confirmLog{}
	env, _ := newDeviceEnv(t, func(o *Options) { o.Confirmer = allowDomainConfirmer(log, nil) })
	ext, _, _ := env.pairDevice("")
	conn, _ := env.bridge.ActiveConnection(env.user)
	script := "document.title"
	call := startEval(env.bridge, EvaluateRequest{SessionID: conn.SessionID, UserID: env.user, TaskID: "task-9",
		TabID: testTabID, ExpectedOrigin: testOrigin, Script: script, TimeoutMS: 3000, Granted: true})
	m, sha := ext.recvEvaluate(script, testPageURL)
	ext.replyResult(m["requestId"], m["tabId"], testPageURL, sha, "ok")
	if _, err := call.wait(t, 3*time.Second); err != nil {
		t.Fatal(err)
	}
	if n := len(log.list()); n != 0 {
		t.Fatalf("已授权不应再询问: %d", n)
	}
	recs := env.audit.waitFor(t, 2*time.Second, func(rs []AuditRecord) bool {
		for _, r := range rs {
			if r.Kind == AuditKindGrant {
				return true
			}
		}
		return false
	})
	for _, r := range recs {
		if r.Kind == AuditKindGrant && !strings.Contains(string(r.Result), "task_grant") {
			t.Fatalf("授权审计应注明来源: %s", r.Result)
		}
	}
}

var _ = errors.New
