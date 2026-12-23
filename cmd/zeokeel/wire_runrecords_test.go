package main

import (
	"context"
	"errors"
	"testing"

	"github.com/zeokeel/zeokeel/internal/platform"
)

type fakeRecordsPurger struct {
	calls int
	err   error
}

func (f *fakeRecordsPurger) PurgeRunRecords(context.Context) (platform.RunRecordsPurgeResult, error) {
	f.calls++
	return platform.RunRecordsPurgeResult{Days: 180, Deleted: map[string]int64{"notification": 3}}, f.err
}

// 运行记录保留系统任务（ADR-527）：调用平台清理，错误原样返回；未接平台时什么都不做。
func TestRunRecordsHook(t *testing.T) {
	if err := runRecordsHook(nil, nil)(context.Background()); err != nil {
		t.Fatalf("未接平台时应跳过：%v", err)
	}
	f := &fakeRecordsPurger{}
	if err := runRecordsHook(f, nil)(context.Background()); err != nil || f.calls != 1 {
		t.Fatalf("calls=%d err=%v", f.calls, err)
	}
	f.err = errors.New("db down")
	if err := runRecordsHook(f, nil)(context.Background()); err == nil {
		t.Fatal("清理失败应返回错误")
	}
	if taskRunRecords != "run_records_retention" || cronRunRecords != "50 4 * * *" {
		t.Fatalf("系统任务 = %s %s", taskRunRecords, cronRunRecords)
	}
}
