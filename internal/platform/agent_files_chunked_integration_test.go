package platform

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 大文件分片上传与断点续传（第 21.11.5 节，ADR-477）集成测试。

// errReader 先返回 data，然后返回错误（模拟网络中断）。
type errReader struct {
	data []byte
	done bool
}

func (r *errReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, errors.New("连接中断")
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		r.done = true
	}
	return n, nil
}

func uploadReq(method, url string, offset int64, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, url, body)
	if method == http.MethodPatch {
		r.Header.Set("Content-Type", workspaceChunkContentType)
		r.Header.Set("Upload-Offset", strconv.FormatInt(offset, 10))
		r.Header.Set("Tus-Resumable", "1.0.0")
	}
	return r
}

func serveUpload(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAssistantFileChunkedUpload(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	e.useAssistantFiles(t, nil, nil, 1<<20)
	alice, bob := e.seedUser(t, uniq("chunk_alice")), e.seedUser(t, uniq("chunk_bob"))
	pa, pb := principal(alice), principal(bob)
	ws := userWorkspace(usersDir, alice)
	h := e.svc.AgentFilesHandler()

	content := bytes.Repeat([]byte("0123456789"), 30) // 300 字节，分 3 片并在中间断开一次
	begin := e.mustInvoke(t, pa, assistantFileUploadBeginID, map[string]any{"name": "大文件.bin", "bytes": len(content)})
	url, _ := begin["url"].(string)
	id, _ := begin["uploadId"].(string)
	if !strings.HasPrefix(url, "/agent/files/uploads/") || id == "" || begin["offset"].(float64) != 0 ||
		begin["chunkBytes"].(float64) != workspaceChunkClientBytes {
		t.Fatalf("begin = %v", begin)
	}

	// 第 1 片
	w := serveUpload(h, uploadReq(http.MethodPatch, url, 0, bytes.NewReader(content[:100])))
	if w.Code != http.StatusNoContent || w.Header().Get("Upload-Offset") != "100" {
		t.Fatalf("PATCH 1 = %d %q %s", w.Code, w.Header().Get("Upload-Offset"), w.Body)
	}
	// 偏移不一致：409 并告知当前偏移
	w = serveUpload(h, uploadReq(http.MethodPatch, url, 0, bytes.NewReader(content[:100])))
	if w.Code != http.StatusConflict || w.Header().Get("Upload-Offset") != "100" {
		t.Fatalf("错误偏移 = %d %q", w.Code, w.Header().Get("Upload-Offset"))
	}
	// 第 2 片传到一半断开：已收到的部分保留
	_ = serveUpload(h, uploadReq(http.MethodPatch, url, 100, &errReader{data: content[100:150]}))
	w = serveUpload(h, uploadReq(http.MethodHead, url, 0, nil))
	if w.Code != http.StatusOK || w.Header().Get("Upload-Offset") != "150" || w.Header().Get("Upload-Length") != "300" {
		t.Fatalf("HEAD = %d offset=%q length=%q", w.Code, w.Header().Get("Upload-Offset"), w.Header().Get("Upload-Length"))
	}

	// 未传完就提交：拒绝
	_, err := e.invoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "大文件.bin", "uploadId": id})
	wantCode(t, err, contract.CodeValidationFailed)

	// 续传剩余部分；超出声明长度的请求体拒绝
	w = serveUpload(h, uploadReq(http.MethodPatch, url, 150, bytes.NewReader(append(append([]byte{}, content[150:]...), 'x'))))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超出长度 = %d", w.Code)
	}
	w = serveUpload(h, uploadReq(http.MethodPatch, url, 150, bytes.NewReader(content[150:])))
	if w.Code != http.StatusNoContent || w.Header().Get("Upload-Offset") != "300" {
		t.Fatalf("续传 = %d %q %s", w.Code, w.Header().Get("Upload-Offset"), w.Body)
	}

	// 别人不能提交
	_, err = e.invoke(t, pb, "platform.assistant.file.upload", map[string]any{"name": "大文件.bin", "uploadId": id})
	wantCode(t, err, contract.CodeNotFound)

	// 提交：改名为最终文件，临时文件删除，写审计
	item := e.mustInvoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "大文件.bin", "uploadId": id})
	if item["path"] != "uploads/大文件.bin" || item["bytes"].(float64) != 300 {
		t.Fatalf("提交 = %v", item)
	}
	if got, _ := os.ReadFile(filepath.Join(ws, "uploads", "大文件.bin")); !bytes.Equal(got, content) {
		t.Fatalf("文件内容不一致（%d 字节）", len(got))
	}
	if ents, _ := os.ReadDir(filepath.Join(ws, workspaceTmpDir)); len(ents) != 0 {
		t.Fatalf("临时文件应已删除：%v", ents)
	}
	var n int
	personalChatScan(t, e, `SELECT count(*) FROM platform.audit WHERE capability_id = 'platform.assistant.file.upload' AND user_id = $1`, []any{alice}, &n)
	if n != 1 {
		t.Fatalf("审计行数 = %d", n)
	}
	// 提交后令牌不能再用
	w = serveUpload(h, uploadReq(http.MethodHead, url, 0, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("提交后 HEAD = %d", w.Code)
	}
	// 篡改令牌
	w = serveUpload(h, uploadReq(http.MethodHead, url+"x", 0, nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("篡改令牌 = %d", w.Code)
	}
	// 下载令牌不能当上传令牌用，上传令牌也不能下载
	dl := e.mustInvoke(t, pa, "platform.assistant.file.download", map[string]any{"path": "uploads/大文件.bin"})
	tok := strings.TrimPrefix(dl["url"].(string), "/agent/files/")
	if w := serveUpload(h, uploadReq(http.MethodHead, "/agent/files/uploads/"+tok, 0, nil)); w.Code != http.StatusUnauthorized {
		t.Fatalf("下载令牌用于上传 = %d", w.Code)
	}
	if w := serveUpload(h, httptest.NewRequest(http.MethodGet, "/agent/files/"+strings.TrimPrefix(url, "/agent/files/uploads/"), nil)); w.Code != http.StatusUnauthorized {
		t.Fatalf("上传令牌用于下载 = %d", w.Code)
	}
}

func TestAssistantFileChunkedUploadLimits(t *testing.T) {
	e := newTestEnv(t)
	usersDir := e.useTempWorkspaces(t)
	e.useAssistantFiles(t, nil, nil, 1<<20)
	alice := e.seedUser(t, uniq("chunk_limit"))
	pa := principal(alice)

	// 单文件上限：默认 1 GiB
	_, err := e.invoke(t, pa, assistantFileUploadBeginID, map[string]any{"name": "a.bin", "bytes": (1 << 30) + 1})
	wantCode(t, err, contract.CodeValidationFailed)
	// 工作区配额：已用 + 本次 > 上限
	e.exec(t, `INSERT INTO platform.user_runtime_limit (user_id, workspace_mb, updated_by, updated_at) VALUES ($1, 256, $1, now())`, alice)
	ws := userWorkspace(usersDir, alice)
	e.svc.runtimeEngine().(*fakeRuntimeEngine).setPath(ws, (256<<20)-10)
	_, err = e.invoke(t, pa, assistantFileUploadBeginID, map[string]any{"name": "a.bin", "bytes": 100})
	if ce := asErr(t, err); ce.Code != contract.CodeValidationFailed || !strings.Contains(ce.Message, "空间不足") {
		t.Fatalf("超出配额 = %v", ce)
	}
	if _, err := e.invoke(t, pa, assistantFileUploadBeginID, map[string]any{"name": "a.bin", "bytes": 5}); err != nil {
		t.Fatalf("配额内 = %v", err)
	}
	// 非法文件名、目录越界
	_, err = e.invoke(t, pa, assistantFileUploadBeginID, map[string]any{"name": "../a.bin", "bytes": 5})
	wantCode(t, err, contract.CodeValidationFailed)
	_, err = e.invoke(t, pa, assistantFileUploadBeginID, map[string]any{"name": "a.bin", "bytes": 5, "dir": "../x"})
	wantCode(t, err, contract.CodeValidationFailed)
	// 既没有内容也没有 uploadId
	_, err = e.invoke(t, pa, "platform.assistant.file.upload", map[string]any{"name": "a.bin"})
	wantCode(t, err, contract.CodeValidationFailed)
}
