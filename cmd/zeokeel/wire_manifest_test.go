package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/platform"
	"github.com/zeokeel/zeokeel/internal/schema/uimanifest"
)

type fakeViewLister struct {
	items []platform.SavedViewItem
	err   error
}

func (f fakeViewLister) List(context.Context, *contract.Principal, string) ([]platform.SavedViewItem, error) {
	return f.items, f.err
}

var _ uimanifest.SavedViews = manifestViews{}

func TestManifestViewsConverts(t *testing.T) {
	base := "pipeline"
	at := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	id := uuid.MustParse("0193a5c0-0000-7000-8000-000000000901")
	mv := manifestViews{list: fakeViewLister{items: []platform.SavedViewItem{
		{ID: id, Object: "opportunity", BaseView: &base, Name: "我的", Spec: json.RawMessage(`{}`), IsDefault: true, UpdatedAt: at},
	}}}
	got, err := mv.List(context.Background(), &contract.Principal{}, "crm")
	require.NoError(t, err)
	assert.Equal(t, []uimanifest.SavedView{{ID: id, Object: "opportunity", BaseView: &base, Name: "我的", Spec: json.RawMessage(`{}`), IsDefault: true, UpdatedAt: at}}, got)

	_, err = manifestViews{list: fakeViewLister{err: assert.AnError}}.List(context.Background(), &contract.Principal{}, "crm")
	assert.ErrorIs(t, err, assert.AnError)

	got, err = manifestViews{}.List(context.Background(), &contract.Principal{}, "crm")
	require.NoError(t, err)
	assert.Empty(t, got, "未启用保存的视图")
}

func TestManifestSpecRegisteredForApp(t *testing.T) {
	a := extTestApp(t)
	w := &wiring{}
	specs := w.manifestSpecs(a, 3)
	require.Len(t, specs, 1)
	assert.Equal(t, a.Key+".ui.manifest", specs[0].ID)
	assert.Empty(t, w.manifestSpecs(nil, 3))
}

type fakeLaunched struct{ launched bool }

func (f fakeLaunched) AppLaunched(context.Context, string) (bool, error) { return f.launched, nil }

var _ uimanifest.AppStatus = manifestAppStatus{}

// manifestAppStatus 把 platform.AppLaunched 适配为 uimanifest.AppStatus（app.launched，第 12.12.1 节）。
func TestManifestAppStatus(t *testing.T) {
	for _, want := range []bool{true, false} {
		got, err := manifestAppStatus{fakeLaunched{want}}.Launched(context.Background(), "crm")
		if err != nil || got != want {
			t.Fatalf("got %v, %v; want %v", got, err, want)
		}
	}
}
