package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/zeokeel/zeokeel/dsl/templates"
)

// soundnessCaseStat 对一个种子做一组变异并跑判定器；finding 非空表示发现检查器漏洞或崩溃，accepted 表示检查器放行了变异后的 DSL。
func soundnessCaseStat(name string, src []byte, seed uint64, n int) (finding string, accepted bool) {
	m, err := newMutator(src, seed)
	if err != nil {
		return "变异器: " + err.Error(), false
	}
	log := m.mutate(n)
	out, err := m.source()
	if err != nil {
		return "", false // 写不回 YAML 的变异不算
	}
	defer func() {
		if p := recover(); p != nil {
			finding = fmt.Sprintf("崩溃：%v\n变异：%s\n%s", p, strings.Join(log, "；"), debug.Stack())
		}
	}()
	_, err = loadLikeRuntime(name, out)
	if err != nil && !errors.Is(err, errRejected) {
		return fmt.Sprintf("过了检查器但运行时失败：%v\n变异：%s", err, strings.Join(log, "；")), true
	}
	return "", err == nil
}

// TestDSLMutationSoundness：对每个官方模板做随机语义变异，检查器要么拒绝，要么保证能发布、能加载（ADR-508）。
// 默认每个模板 ZK_DSL_FUZZ_N（缺省 20）组；-short 时跳过。
func TestDSLMutationSoundness(t *testing.T) {
	if testing.Short() {
		t.Skip("变异测试较慢，-short 时跳过")
	}
	n := 20
	if v, err := strconv.Atoi(os.Getenv("ZK_DSL_FUZZ_N")); err == nil {
		n = v
	}
	base := uint64(1)
	if v, err := strconv.ParseUint(os.Getenv("ZK_DSL_FUZZ_SEED"), 10, 64); err == nil {
		base = v
	}
	var mu sync.Mutex
	accepted, total := 0, 0
	t.Cleanup(func() { t.Logf("检查器放行 %d / %d 组变异", accepted, total) })
	for _, sd := range fuzzSeeds(t) {
		name, src := sd.name, sd.src
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for i := range n {
				seed := base*1_000_003 + uint64(i)
				f, ok := soundnessCaseStat(name, src, seed, 1+int(seed%3))
				mu.Lock()
				total++
				if ok {
					accepted++
				}
				mu.Unlock()
				if f != "" {
					t.Errorf("种子 %d：%s", seed, f)
				}
			}
		})
	}
}

type fuzzSeed struct {
	name string
	src  []byte
}

// fuzzSeeds 是变异的起点：全部官方模板与正向用例库（testdata/dslcorpus/valid）。
func fuzzSeeds(t testing.TB) []fuzzSeed {
	var out []fuzzSeed
	for _, name := range templates.Names() {
		src, err := templates.Source(name)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fuzzSeed{name, src})
	}
	files, _ := filepath.Glob("testdata/dslcorpus/valid/*.yaml")
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, fuzzSeed{"corpus/" + strings.TrimSuffix(filepath.Base(f), ".yaml"), src})
	}
	return out
}
