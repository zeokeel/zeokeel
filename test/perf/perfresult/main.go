// Command perfresult 把 k6 结果（test/perf/k6/lib.js summary() 写出的 JSON）写入结果库并与基线对比
// （规格第 17.1 节 "性能测试：每个里程碑运行，结果入库对比"；第 17.4 节夜间流水线 "回退时提缺陷"）。
//
//	perfresult ingest  -dsn <结果库> -label <标签> [-revision <提交>] [-baseline <标签>] [-tolerance 0.1] results/*.json
//	perfresult compare -dsn <结果库> -run <运行 ID> [-baseline <标签>] [-tolerance 0.1]
//	perfresult check   results/*.json        （不入库，只检查阈值）
//
// 基线默认为上一次运行；-baseline 给出标签时为该标签最近的一次运行（例如上一个里程碑）。
// 任一阈值未通过（第 1.5 节指标不达标）或任一统计量变差超过容差时退出码为 1。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	ctx := context.Background()
	var err error
	switch os.Args[1] {
	case "ingest":
		err = ingest(ctx, os.Args[2:])
	case "compare":
		err = compare(ctx, os.Args[2:])
	case "check":
		err = check(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "perfresult：", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "用法：perfresult ingest|compare|check …（见 go doc ./test/perf/perfresult）")
	os.Exit(2)
}

var errRegressed = errors.New("性能不达标或回退")

func readSummaries(files []string) ([]*Summary, error) {
	if len(files) == 0 {
		return nil, errors.New("没有结果文件")
	}
	var out []*Summary
	for _, f := range files {
		r, err := os.Open(f)
		if err != nil {
			return nil, err
		}
		s, err := ParseSummary(r)
		_ = r.Close()
		if err != nil {
			return nil, fmt.Errorf("%s：%w", f, err)
		}
		out = append(out, s)
	}
	return out, nil
}

func reportThresholds(ths []Threshold) bool {
	failed := FailedThresholds(ths)
	for _, t := range failed {
		fmt.Printf("阈值未通过：%s %s %s\n", t.Scenario, t.Metric, t.Expr)
	}
	return len(failed) == 0
}

func check(args []string) error {
	sums, err := readSummaries(args)
	if err != nil {
		return err
	}
	ok := true
	for _, s := range sums {
		ok = reportThresholds(s.Thresholds) && ok
	}
	if !ok {
		return errRegressed
	}
	fmt.Println("全部阈值通过")
	return nil
}

func openStore(ctx context.Context, dsn string) (*Store, error) {
	if dsn == "" {
		dsn = os.Getenv("ZEOKEEL_PERF_RESULTS_DSN")
	}
	if dsn == "" {
		return nil, errors.New("需要 -dsn 或环境变量 ZEOKEEL_PERF_RESULTS_DSN")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	st := &Store{Pool: pool}
	return st, st.Migrate(ctx)
}

func ingest(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ingest", flag.ExitOnError)
	dsn := fs.String("dsn", "", "结果库 DSN（默认 ZEOKEEL_PERF_RESULTS_DSN）")
	label := fs.String("label", "", "运行标签（例如 m4、nightly）")
	revision := fs.String("revision", "", "被测版本（提交号）")
	baseline := fs.String("baseline", "", "基线标签（默认上一次运行）")
	tol := fs.Float64("tolerance", 0.10, "相对容差")
	_ = fs.Parse(args)
	if *label == "" {
		return errors.New("需要 -label")
	}
	sums, err := readSummaries(fs.Args())
	if err != nil {
		return err
	}
	st, err := openStore(ctx, *dsn)
	if err != nil {
		return err
	}
	defer st.Pool.Close()
	id, err := st.Insert(ctx, *label, *revision, sums)
	if err != nil {
		return err
	}
	fmt.Printf("已入库：运行 %d（%d 个场景）\n", id, len(sums))
	return compareRun(ctx, st, id, *baseline, *tol)
}

func compare(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("compare", flag.ExitOnError)
	dsn := fs.String("dsn", "", "结果库 DSN（默认 ZEOKEEL_PERF_RESULTS_DSN）")
	run := fs.Int64("run", 0, "运行 ID")
	baseline := fs.String("baseline", "", "基线标签（默认上一次运行）")
	tol := fs.Float64("tolerance", 0.10, "相对容差")
	_ = fs.Parse(args)
	st, err := openStore(ctx, *dsn)
	if err != nil {
		return err
	}
	defer st.Pool.Close()
	return compareRun(ctx, st, *run, *baseline, *tol)
}

func compareRun(ctx context.Context, st *Store, run int64, baseline string, tol float64) error {
	cur, ths, err := st.Load(ctx, run)
	if err != nil {
		return err
	}
	ok := reportThresholds(ths)
	var baseID int64
	if baseline != "" {
		baseID, err = st.LatestWithLabel(ctx, baseline, run)
	} else {
		baseID, err = st.Previous(ctx, run)
	}
	if err != nil {
		fmt.Println("没有基线，跳过对比：", err)
	} else {
		base, _, err := st.Load(ctx, baseID)
		if err != nil {
			return err
		}
		diffs := Compare(base, cur, tol)
		fmt.Printf("运行 %d 对比基线 %d（容差 %.0f%%）：\n%s", run, baseID, tol*100, FormatDiffs(diffs))
		for _, d := range diffs {
			ok = ok && !d.Regressed
		}
	}
	if !ok {
		return errRegressed
	}
	return nil
}
