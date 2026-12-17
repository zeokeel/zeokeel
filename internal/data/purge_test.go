package data

import "testing"

func TestDecodePurgePayload(t *testing.T) {
	p, err := DecodePurgePayload([]byte(`{"app":"crm"}`))
	if err != nil || p.App != "crm" {
		t.Fatal(p, err)
	}
	for _, b := range []string{`{}`, `x`} {
		if _, err := DecodePurgePayload([]byte(b)); err == nil {
			t.Errorf("%s 应报错", b)
		}
	}
}
