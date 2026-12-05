// Go-only tests for the JSON value model (JSON.parse / JSON.stringify parity).

package sessionformat

import (
	"math"
	"testing"
)

func TestJSONRoundTripMatchesJavaScript(t *testing.T) {
	cases := map[string]string{
		`{"b":1,"a":2,"10":3,"2":4,"01":5}`:             `{"2":4,"10":3,"b":1,"a":2,"01":5}`,
		`{"a":1,"b":2,"a":3}`:                           `{"a":3,"b":2}`,
		`[1e21,1e-7,0.000001,123456789012345680000,-0]`: `[1e+21,1e-7,0.000001,123456789012345680000,0]`,
		`" <>&\u0001\u007f"`:                            "\" <>&\\u0001\u007f\"",
		`{"x":[true,false,null,"é"]}`:                   `{"x":[true,false,null,"é"]}`,
		`1.5`:                                           `1.5`,
		`4294967294`:                                    `4294967294`,
		`{"4294967295":1,"4294967294":2}`:               `{"4294967294":2,"4294967295":1}`,
	}
	for in, want := range cases {
		v, err := ParseJSON([]byte(in))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if got := Stringify(v); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
	v, _ := ParseJSON([]byte(`-0`))
	if f := v.(float64); f != 0 || !math.Signbit(f) {
		t.Fatalf("-0 lost")
	}
	if _, err := ParseJSON([]byte(`{} x`)); err == nil {
		t.Fatal("trailing garbage admitted")
	}
}

func TestObjectSpreadSemantics(t *testing.T) {
	o := NewObject("type", "a", "seq", 1, "data", NewObject())
	w := o.With("type", "b", "extra", true)
	if Stringify(w) != `{"type":"b","seq":1,"data":{},"extra":true}` || Stringify(o) != `{"type":"a","seq":1,"data":{}}` {
		t.Fatalf("spread: %s / %s", Stringify(w), Stringify(o))
	}
	if Stringify(w.Without("seq")) != `{"type":"b","data":{},"extra":true}` {
		t.Fatal("rest")
	}
	if !IsUndefined(o.At("missing")) || o.Has("missing") {
		t.Fatal("undefined")
	}
}
