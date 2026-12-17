package files

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// AppDeleter 删除一个应用在存储中的全部对象（apps/<key>/ 前缀，第 6.19.2 节第 7 步）。
// 本地与 S3 后端都实现；对象不存在时不报错，可重复执行。
type AppDeleter interface {
	DeleteApp(ctx context.Context, app string) error
}

// appPrefix 返回 apps/<key>/（测试环境 apps/<key>/test/；校验应用 key，防止路径穿越）。
// 删除正式版应用的前缀包含其测试环境的附件（应用删除连带删除测试环境，第 6.19.2 节）。
func appPrefix(app string) (string, error) {
	d, err := appDir(app)
	if err != nil {
		return "", fmt.Errorf("删除应用附件: %w", err)
	}
	return "apps/" + d + "/", nil
}

// DeleteApp 删除 <dir>/apps/<key> 目录。
func (s *LocalStore) DeleteApp(_ context.Context, app string) error {
	p, err := appPrefix(app)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(s.dir, filepath.FromSlash(p))); err != nil {
		return fmt.Errorf("删除应用附件: %w", err)
	}
	return nil
}

// DeleteApp 分页列出 <prefix>/apps/<key>/ 下的对象并逐个删除。
func (s *S3Store) DeleteApp(ctx context.Context, app string) error {
	p, err := appPrefix(app)
	if err != nil {
		return err
	}
	if s.prefix != "" {
		p = s.prefix + "/" + p
	}
	pg := s3.NewListObjectsV2Paginator(s.c, &s3.ListObjectsV2Input{Bucket: aws.String(s.bucket), Prefix: aws.String(p)})
	for pg.HasMorePages() {
		out, err := pg.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("列出 S3 对象: %w", err)
		}
		for _, o := range out.Contents {
			if _, err := s.c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: o.Key}); err != nil && !isNotFound(err) {
				return fmt.Errorf("从 S3 删除: %w", err)
			}
		}
	}
	return nil
}

var (
	_ AppDeleter = (*LocalStore)(nil)
	_ AppDeleter = (*S3Store)(nil)
)
