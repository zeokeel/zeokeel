package platform

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 分片上传（ADR-477）的纯逻辑：临时文件保留期、设置校验。

func TestSweepWorkspaceTmpKeepsChunkUploads(t *testing.T) {
	ctx := context.Background()
	root := wsTempDir(t)
	now := time.Now()
	wsWrite(t, root, workspaceTmpDir+"/"+workspaceChunkTmpPrefix+"live", "x", now.Add(-3*time.Hour))
	wsWrite(t, root, workspaceTmpDir+"/"+workspaceChunkTmpPrefix+"stale", "x", now.Add(-workspaceChunkTTL-time.Minute))
	n, err := sweepWorkspaceTmp(ctx, root, now, time.Hour)
	if err != nil || n != 1 {
		t.Fatalf("清理 = %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(root, workspaceTmpDir, workspaceChunkTmpPrefix+"live")); err != nil {
		t.Fatal("24 小时内有写入的分片上传不应清理")
	}
	if _, err := os.Stat(filepath.Join(root, workspaceTmpDir, workspaceChunkTmpPrefix+"stale")); !os.IsNotExist(err) {
		t.Fatal("超过 24 小时的分片上传应清理")
	}
}

func TestValidateWorkspaceUploadSetting(t *testing.T) {
	for _, tc := range []struct {
		v  any
		ok bool
	}{{float64(1024), true}, {float64(1), true}, {float64(10240), true}, {float64(0), false}, {float64(10241), false}, {1.5, false}, {"1024", false}} {
		handled, msg := validateWorkspaceUploadSetting(SettingAgentWorkspaceUploadMax, tc.v)
		if !handled || (msg == "") != tc.ok {
			t.Errorf("%v: handled=%v msg=%q", tc.v, handled, msg)
		}
	}
	if handled, _ := validateWorkspaceUploadSetting("agent.other", float64(1)); handled {
		t.Error("其他键不应处理")
	}
	if err := validateSetting(SettingAgentWorkspaceUploadMax, []byte(`0`)); err == nil {
		t.Error("settings.update 应拒绝 0")
	}
}
