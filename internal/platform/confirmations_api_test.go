package platform

import (
	"testing"

	"github.com/zeokeel/zeokeel/internal/contract"
)

// ADR-080：API 令牌与 MCP 令牌一样按 scope 限定可读取的确认。
func TestConfirmationVisibleAPI(t *testing.T) {
	p := &contract.Principal{Channel: contract.ChannelAPI, Scopes: []string{"app:crm:read"}}
	if !confirmationVisible(p, "crm.customer.delete") || confirmationVisible(p, "hr.employee.delete") {
		t.Fatal("API 令牌只能读取 scope 覆盖的应用的确认")
	}
	if !confirmationVisible(&contract.Principal{Channel: contract.ChannelUI}, "hr.employee.delete") {
		t.Fatal("界面不受限")
	}
}
