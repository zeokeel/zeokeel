//go:build tools

// Package tools 固定规格第 2 章列出的依赖，使 go mod tidy 不会移除尚未使用的模块。
//
// 本文件只在 `-tags tools` 下编译（go run -tags tools ./tools 等），不进入任何生产二进制；
// 其中 otelpgx / otelhttp 目前尚未接线（仅规格第 2 章登记为已选依赖），待观测埋点接入后由代码直接引用。
package tools

import (
	_ "cel.dev/cel-go/cel"
	_ "github.com/adhocore/gronx"
	_ "github.com/aws/aws-sdk-go-v2/aws"
	_ "github.com/aws/aws-sdk-go-v2/service/s3"
	_ "github.com/coreos/go-oidc/v3/oidc"
	_ "github.com/dop251/goja"
	_ "github.com/exaring/otelpgx"
	_ "github.com/gabriel-vasile/mimetype"
	_ "github.com/go-ego/gse"
	_ "github.com/go-ldap/ldap/v3"
	_ "github.com/go-webauthn/webauthn/webauthn"
	_ "github.com/goccy/go-yaml"
	_ "github.com/google/uuid"
	_ "github.com/invopop/jsonschema"
	_ "github.com/jackc/pgerrcode"
	_ "github.com/jackc/pgx/v5"
	_ "github.com/knadh/koanf/v2"
	_ "github.com/ledongthuc/pdf"
	_ "github.com/maypok86/otter/v2"
	_ "github.com/microcosm-cc/bluemonday"
	_ "github.com/modelcontextprotocol/go-sdk/mcp"
	_ "github.com/oklog/ulid/v2"
	_ "github.com/open-workflow-specification/sdk-go/v4/model"
	_ "github.com/pquerna/otp/totp"
	_ "github.com/prometheus/client_golang/prometheus"
	_ "github.com/santhosh-tekuri/jsonschema/v6"
	_ "github.com/spf13/cobra"
	_ "github.com/stretchr/testify/require"
	_ "github.com/testcontainers/testcontainers-go/modules/postgres"
	_ "github.com/wneessen/go-mail"
	_ "github.com/xuri/excelize/v2"
	_ "github.com/zitadel/oidc/v3/pkg/op"
	_ "go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	_ "go.opentelemetry.io/otel"
	_ "golang.org/x/crypto/argon2"
	_ "golang.org/x/time/rate"
)
