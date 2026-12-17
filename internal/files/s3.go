package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// S3Config 是 S3 兼容后端的配置（第 13.1.1 节，files.s3.*）。凭据由调用方从
// access_key_id_file / secret_access_key_file 读取后传入。
type S3Config struct {
	Endpoint        string // 为空时使用 AWS 默认端点
	Region          string
	Bucket          string
	Prefix          string
	AccessKeyID     string
	SecretAccessKey string
	ForcePathStyle  bool
	// HTTPClient 可选：为空时使用 SDK 默认客户端。S3 是部署者配置的基础设施端点，不属于第 16.6 节
	// "代表用户或应用发起的出站请求"。
	HTTPClient s3.HTTPClient
}

// S3Store 是 S3 兼容后端：<prefix>/apps/<key>/<sha256 前 2 位>/<sha256>。
type S3Store struct {
	c      *s3.Client
	pre    *s3.PresignClient
	bucket string
	prefix string
}

// NewS3Store 创建 S3 后端。
func NewS3Store(cfg S3Config) (*S3Store, error) {
	if cfg.Bucket == "" || cfg.Region == "" {
		return nil, errors.New("files.s3: bucket 与 region 必填")
	}
	opts := s3.Options{
		Region:       cfg.Region,
		UsePathStyle: cfg.ForcePathStyle,
		// 只在必需时计算校验和：兼容不支持 aws-chunked 尾部校验的 S3 兼容存储（MinIO 旧版本、Ceph 等）。
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	}
	if cfg.Endpoint != "" {
		opts.BaseEndpoint = aws.String(cfg.Endpoint)
	}
	if cfg.AccessKeyID != "" {
		creds := aws.Credentials{AccessKeyID: cfg.AccessKeyID, SecretAccessKey: cfg.SecretAccessKey, Source: "zeokeel-config"}
		opts.Credentials = aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return creds, nil })
	}
	if cfg.HTTPClient != nil {
		opts.HTTPClient = cfg.HTTPClient
	}
	c := s3.New(opts)
	return &S3Store{c: c, pre: s3.NewPresignClient(c), bucket: cfg.Bucket, prefix: strings.Trim(cfg.Prefix, "/")}, nil
}

// Backend 返回 s3。
func (s *S3Store) Backend() string { return BackendS3 }

func (s *S3Store) key(k ObjectKey) string {
	if s.prefix == "" {
		return k.rel()
	}
	return s.prefix + "/" + k.rel()
}

// Put 上传对象（body 可重放，SDK 计算签名所需的哈希）。
func (s *S3Store) Put(ctx context.Context, k ObjectKey, body io.ReadSeeker, size int64) error {
	if err := k.Validate(); err != nil {
		return err
	}
	_, err := s.c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(s.key(k)),
		Body: body, ContentLength: aws.Int64(size), ContentType: aws.String("application/octet-stream"),
	})
	if err != nil {
		return fmt.Errorf("上传到 S3: %w", err)
	}
	return nil
}

func isNotFound(err error) bool {
	var re *awshttp.ResponseError
	return errors.As(err, &re) && re.HTTPStatusCode() == http.StatusNotFound
}

// Open 读取对象。
func (s *S3Store) Open(ctx context.Context, k ObjectKey) (io.ReadCloser, error) {
	if err := k.Validate(); err != nil {
		return nil, err
	}
	out, err := s.c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.key(k))})
	if isNotFound(err) {
		return nil, ErrObjectNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("从 S3 读取: %w", err)
	}
	return out.Body, nil
}

// Delete 删除对象（不存在不报错）。
func (s *S3Store) Delete(ctx context.Context, k ObjectKey) error {
	if err := k.Validate(); err != nil {
		return err
	}
	_, err := s.c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.key(k))})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("从 S3 删除: %w", err)
	}
	return nil
}

// Exists 用 HEAD 检查对象。
func (s *S3Store) Exists(ctx context.Context, k ObjectKey) (bool, error) {
	if err := k.Validate(); err != nil {
		return false, err
	}
	_, err := s.c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.key(k))})
	if isNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("检查 S3 对象: %w", err)
	}
	return true, nil
}

// PresignGet 生成预签名下载 URL（默认 60 秒，第 13.1.4 节第 4 步），并通过 response-content-*
// 参数强制 Content-Disposition 与 Content-Type（非图片、PDF 一律 attachment）。
func (s *S3Store) PresignGet(ctx context.Context, k ObjectKey, o PresignOptions) (string, error) {
	if err := k.Validate(); err != nil {
		return "", err
	}
	ttl := o.TTL
	if ttl <= 0 {
		ttl = DownloadTokenTTL
	}
	ct := o.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	req, err := s.pre.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(s.key(k)),
		ResponseContentDisposition: aws.String(ContentDisposition(o.Inline && Previewable(ct), o.Filename)),
		ResponseContentType:        aws.String(ct),
		ResponseCacheControl:       aws.String("private, no-store"),
	}, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", fmt.Errorf("生成 S3 预签名 URL: %w", err)
	}
	return req.URL, nil
}

var _ Store = (*S3Store)(nil)
var _ Store = (*LocalStore)(nil)
