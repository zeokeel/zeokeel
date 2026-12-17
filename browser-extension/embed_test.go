package browserext

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io/fs"
	"sort"
	"testing"
)

func TestPackageZip(t *testing.T) {
	b, err := Zip()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	for _, want := range []string{"manifest.json", "src/service-worker.js", "src/popup.html", "src/protocol.js", "icons/icon128.png"} {
		if !names[want] {
			t.Errorf("安装包缺少 %s：%v", want, names)
		}
	}
	for n := range names {
		if len(n) > 5 && (n[:5] == "dist/" || n[:6] == "tests/" || n[len(n)-3:] == ".go") {
			t.Errorf("安装包不应包含 %s", n)
		}
	}
	var m struct{ Version string }
	raw, _ := files.ReadFile("manifest.json")
	_ = json.Unmarshal(raw, &m)
	if Version() == "" || Version() != m.Version {
		t.Fatalf("Version() = %q，manifest = %q", Version(), m.Version)
	}
}

// TestManifestReferencesEmbedded 与 scripts/package.sh 的 manifest 引用校验保持一致：
// manifest 引用的后台脚本、弹窗、图标与 README 必须都在内嵌文件集中；内嵌 zip 的文件集必须等于
// package.sh 打包的集合（manifest.json、README.md、src/、icons/ 下全部文件），防止两端不对称。
func TestManifestReferencesEmbedded(t *testing.T) {
	raw, err := files.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Background struct {
			ServiceWorker string `json:"service_worker"`
		} `json:"background"`
		Action struct {
			DefaultPopup string            `json:"default_popup"`
			DefaultIcon  map[string]string `json:"default_icon"`
		} `json:"action"`
		Icons map[string]string `json:"icons"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	required := []string{m.Background.ServiceWorker, m.Action.DefaultPopup, "README.md"}
	for _, p := range m.Icons {
		required = append(required, p)
	}
	for _, p := range m.Action.DefaultIcon {
		required = append(required, p)
	}
	for _, p := range required {
		if p == "" {
			t.Fatal("manifest 存在空引用")
		}
		if _, err := files.ReadFile(p); err != nil {
			t.Errorf("manifest 引用的文件未内嵌: %s", p)
		}
	}

	want := map[string]bool{"manifest.json": true, "README.md": true}
	for _, dir := range []string{"src", "icons"} {
		err := fs.WalkDir(files, dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				want[path] = true
			}
			return nil
		})
		if err != nil {
			t.Fatalf("遍历 %s: %v", dir, err)
		}
	}
	b, err := Zip()
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		got = append(got, f.Name)
	}
	wantList := make([]string, 0, len(want))
	for n := range want {
		wantList = append(wantList, n)
	}
	sort.Strings(got)
	sort.Strings(wantList)
	if len(got) != len(wantList) {
		t.Fatalf("内嵌 zip 文件集 %v，期望 %v", got, wantList)
	}
	for i := range got {
		if got[i] != wantList[i] {
			t.Fatalf("内嵌 zip 文件集 %v，期望 %v", got, wantList)
		}
	}
}
