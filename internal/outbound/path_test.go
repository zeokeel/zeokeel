package outbound

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizePath(t *testing.T) {
	ok := map[string]string{
		"":                "/",
		"/":               "/",
		"/a/b":            "/a/b",
		"a/b":             "/a/b",
		"//a///b/":        "/a/b/",
		"/a/./b":          "/a/b",
		"/a/b/../c":       "/a/c",
		"/a/%62":          "/a/b",
		"/a/%2e%2e/b":     "/b",
		"/api/v1/../v2/x": "/api/v2/x",
		"/a/b/..":         "/a",
		"/%E4%B8%AD":      "/中",
	}
	for in, want := range ok {
		got, err := NormalizePath(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{
		"/..", "/a/../..", "/a/%2e%2e/%2e%2e", // 越过根
		"/a/%252f", "/a/%255c", "/a/%252e", "/a/%252F", // 解码后仍含编码的 / \ .
		"/a/%zz", // 非法编码
		"/a\\..\\b",
	} {
		_, err := NormalizePath(in)
		assert.Error(t, err, in)
	}
}

func TestMatchPath(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"/api/orders", "/api/orders", true},
		{"/api/orders/*", "/api/orders/1", true},
		{"/api/orders/*", "/api/orders/1/items", false},
		{"/api/orders/*", "/api/orders", false},
		{"/api/*/items", "/api/o/items", true},
		{"/api/*/items", "/api/o/x/items", false},
		{"/api/*", "/api/", false},
		{"/a", "/b", false},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, MatchPath(c.pattern, c.path), "%s ~ %s", c.pattern, c.path)
	}
}

func TestCheckPath(t *testing.T) {
	p, err := CheckPath("/api//orders/./1", []string{"/api/orders/*"})
	require.NoError(t, err)
	assert.Equal(t, "/api/orders/1", p)

	_, err = CheckPath("/api/orders/../admin", []string{"/api/orders/*"})
	requireDenied(t, err, "路径")
	_, err = CheckPath("/../x", []string{"/*"})
	requireDenied(t, err, "路径")

	p, err = CheckPath("/any//thing", nil)
	require.NoError(t, err, "未声明白名单时只规范化")
	assert.Equal(t, "/any/thing", p)
}
