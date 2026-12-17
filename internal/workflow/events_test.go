package workflow

import (
	"encoding/json"
	"testing"
)

func ev(t *testing.T, s string) *CloudEvent {
	t.Helper()
	var e CloudEvent
	if err := json.Unmarshal([]byte(s), &e); err != nil {
		t.Fatal(err)
	}
	return &e
}

func TestCloudEventRoundTripKeepsExtensions(t *testing.T) {
	e := ev(t, `{"specversion":"1.0","id":"1","source":"zeokeel://d/crm","type":"com.example.paas.record.created","subject":"crm/opp","time":"2026-01-01T00:00:00Z","data":{"a":1},"zeokeeldepth":2,"x":"y"}`)
	if e.Depth != 2 || e.Type != "com.example.paas.record.created" || e.Extensions["x"] != "y" {
		t.Fatalf("%+v", e)
	}
	b, _ := json.Marshal(e)
	var m map[string]any
	json.Unmarshal(b, &m)
	if m["zeokeeldepth"] != 2.0 || m["x"] != "y" || m["specversion"] != "1.0" || m["subject"] != "crm/opp" {
		t.Fatalf("%s", b)
	}
	e.Depth = 0
	b, _ = json.Marshal(e)
	json.Unmarshal(b, &m)
	if _, ok := m["zeokeeldepth"]; ok && m["zeokeeldepth"] != nil {
		// 0 时省略
		var m2 map[string]any
		json.Unmarshal(b, &m2)
		if _, ok := m2["zeokeeldepth"]; ok {
			t.Fatalf("depth 0 应省略: %s", b)
		}
	}
}

func TestFilterMatch(t *testing.T) {
	e := ev(t, `{"specversion":"1.0","id":"1","source":"s","type":"t.record.transitioned","subject":"crm/opportunity",
		"data":{"transition":"win","record":{"id":"r1","tags":["a","b"],"owner":{"id":"u1","name":"n"}}}}`)
	cases := []struct {
		filter string
		want   bool
	}{
		{`{"type":"t.record.transitioned"}`, true},
		{`{"type":"t.record.transitioned","subject":"crm/opportunity"}`, true},
		{`{"type":"t.record.created"}`, false},
		{`{"data":{"transition":"win"}}`, true},
		{`{"data":{"transition":"lose"}}`, false},
		{`{"data":{"record":{"owner":{"id":"u1"}}}}`, true}, // 对象递归子集
		{`{"data":{"record":{"tags":["a","b"]}}}`, true},    // 数组整体相等
		{`{"data":{"record":{"tags":["a"]}}}`, false},       // 数组不做子集
		{`{"data":{"missing":null}}`, false},                // 键必须存在
		{`{"source":"s","id":"1"}`, true},
		{`{"source":"other"}`, false},
		{`{"zeokeeldepth":3}`, false},
		{`{}`, true},
	}
	for _, c := range cases {
		var f EventFilter
		if err := json.Unmarshal([]byte(c.filter), &f); err != nil {
			t.Fatal(err)
		}
		if got := f.Matches(e); got != c.want {
			t.Errorf("%s: got %v want %v", c.filter, got, c.want)
		}
	}
}

func TestEventSubjectApp(t *testing.T) {
	e := &CloudEvent{Subject: "crm/opportunity"}
	if e.App() != "crm" {
		t.Fatal(e.App())
	}
}
