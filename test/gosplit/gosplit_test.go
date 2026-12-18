package gosplit

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// fakeGo 写一个假的 go 命令：`test -list` 输出固定用例清单；`test -run <re>` 把收到的参数记到 $FAKE_LOG，
// 用例名含 Fail 时以非零退出（模拟测试失败）。
func fakeGo(t *testing.T, names []string) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	log = filepath.Join(dir, "calls.log")
	list := strings.Join(names, "\n")
	script := `#!/bin/sh
for a in "$@"; do if [ "$a" = "-list" ]; then printf '%s\nok  \tpkg\t0.1s\n' "` + list + `"; exit 0; fi; done
echo "$*" >>"$FAKE_LOG"
case "$*" in *Fail*) exit 1;; esac
exit 0
`
	bin = filepath.Join(dir, "go")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func runSplit(t *testing.T, bin, log string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{"gosplit.sh"}, args...)...)
	cmd.Env = append(os.Environ(), "GO="+bin, "FAKE_LOG="+log)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

var runRe = regexp.MustCompile(`-run \^\(([^)]*)\)\$`)

// 每个顶层用例恰好落在一片里；各片互不重叠；额外参数原样传给 go test。
func TestSplitCoversEachTestOnce(t *testing.T) {
	names := []string{"TestA", "TestB", "TestC", "TestD", "TestE", "ExampleF", "FuzzG"}
	bin, log := fakeGo(t, names)
	for k := 0; k < 3; k++ {
		if out, err := runSplit(t, bin, log, "./pkg", "3", itoa(k), "-tags", "ne", "-race"); err != nil {
			t.Fatalf("分片 %d 失败: %v\n%s", k, err, out)
		}
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if !strings.Contains(line, "-tags ne -race") || !strings.HasSuffix(line, " ./pkg") {
			t.Errorf("参数没有原样透传: %q", line)
		}
		m := runRe.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("没有 -run 正则: %q", line)
		}
		got = append(got, strings.Split(m[1], "|")...)
	}
	slices.Sort(got)
	want := slices.Clone(names)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("各片合起来应正好是全部用例：got %v want %v", got, want)
	}
}

// 片数多于用例数时多出来的片什么都不跑，正常退出。
func TestSplitEmptyPart(t *testing.T) {
	bin, log := fakeGo(t, []string{"TestOnly"})
	out, err := runSplit(t, bin, log, "./pkg", "4", "3")
	if err != nil {
		t.Fatalf("空分片应成功: %v\n%s", err, out)
	}
	if _, err := os.Stat(log); err == nil {
		t.Error("空分片不应调用 go test -run")
	}
}

// 测试失败时脚本以非零退出；参数错误时也非零退出。
func TestSplitPropagatesFailure(t *testing.T) {
	bin, log := fakeGo(t, []string{"TestFail"})
	if _, err := runSplit(t, bin, log, "./pkg", "1", "0"); err == nil {
		t.Error("用例失败时应非零退出")
	}
	for _, args := range [][]string{{"./pkg"}, {"./pkg", "0", "0"}, {"./pkg", "2", "2"}, {"./pkg", "x", "0"}} {
		if _, err := runSplit(t, bin, log, args...); err == nil {
			t.Errorf("参数 %v 应报错", args)
		}
	}
}

func itoa(i int) string { return string(rune('0' + i)) }
