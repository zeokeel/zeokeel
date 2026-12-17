package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/dsl"
)

// platform.app.list 的 branding：取 Application 的 branding 并填入默认值，icon 取 spec.icon（第 10.13 节）。
func TestBrandingOf(t *testing.T) {
	a := &dsl.Application{Header: dsl.Header{Kind: dsl.KindApplication, Metadata: dsl.Metadata{Name: "crm", Title: "客户关系管理"}},
		Spec: dsl.ApplicationSpec{Icon: "briefcase"}}
	assert.Equal(t, platform.AppBrandingInfo{Title: "客户关系管理", Icon: "briefcase", PrimaryColor: platform.DefaultPrimaryColor}, brandingOf(a))
	a.Spec.Branding = &dsl.Branding{Title: "销售站", PrimaryColor: "#1A7F4B", Logo: "data:image/png;base64,AAAA"}
	assert.Equal(t, platform.AppBrandingInfo{Title: "销售站", Icon: "briefcase", Logo: "data:image/png;base64,AAAA", PrimaryColor: "#1A7F4B"}, brandingOf(a))
}
