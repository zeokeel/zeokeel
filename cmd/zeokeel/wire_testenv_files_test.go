package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingAppDeleter struct{ got []string }

func (r *recordingAppDeleter) DeleteApp(_ context.Context, app string) error {
	r.got = append(r.got, app)
	return nil
}

// 测试环境附件删除（testenv.Deps.Files）只删 apps/<key>/test/：以 "<key>@test" 调用存储的 DeleteApp。
func TestTestFilesDeleter(t *testing.T) {
	d := &recordingAppDeleter{}
	require.NoError(t, testFilesDeleter{open: func() (appDeleterStore, error) { return d, nil }}.DeleteTestFiles(context.Background(), "crm"))
	assert.Equal(t, []string{"crm@test"}, d.got)
}
