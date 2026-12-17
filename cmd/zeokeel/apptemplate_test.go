package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// 内置模板：按部署组名与应用 key 改写后作为首次发布的 DSL 源（第 6.19.1 节）。
func TestTemplateSource(t *testing.T) {
	src, err := templateSource("crm", "sales", "corp.example.org")
	require.NoError(t, err)
	s := string(src)
	assert.Contains(t, s, "apiVersion: corp.example.org/v1")
	assert.NotContains(t, s, "paas.example.com")
	assert.Contains(t, s, "name: sales")

	empty, err := templateSource("", "x", "corp.example.org")
	require.NoError(t, err)
	assert.Empty(t, empty, "空白应用")

	_, err = templateSource("nope", "x", "corp.example.org")
	require.Error(t, err)
	assert.Equal(t, contract.CodeInvalidInput, contract.AsError(err).Code)
	assert.True(t, strings.Contains(err.Error(), "nope"))
}
