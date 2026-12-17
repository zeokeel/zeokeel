package main

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/search"
)

type fakeDataVis struct {
	gotLinks []data.FileLink
	gotIDs   []uuid.UUID
}

func (f *fakeDataVis) UploadTarget(context.Context, string, *contract.Principal, string, string) (*data.FileTarget, error) {
	return &data.FileTarget{ObjectID: "obj_1", FieldID: "fld_1", MaxSize: 10, Accept: []string{"image/*"}}, nil
}

func (f *fakeDataVis) LinksReadable(_ context.Context, _ string, _ *contract.Principal, links []data.FileLink) (bool, error) {
	f.gotLinks = links
	return true, nil
}

func (f *fakeDataVis) Searchable(context.Context, string, *contract.Principal, []string) ([]data.SearchScope, error) {
	return []data.SearchScope{{Object: "customer", ObjectID: "obj_1", Fields: []string{"fld_1"}}}, nil
}

func (f *fakeDataVis) Visible(_ context.Context, _ string, _ *contract.Principal, _ string, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	f.gotIDs = ids
	return map[uuid.UUID]string{ids[0]: "甲"}, nil
}

func (f *fakeDataVis) Document(_ context.Context, _, objectID string, id uuid.UUID) (*data.SearchDocument, error) {
	if objectID == "gone" {
		return nil, nil
	}
	o := uuid.New()
	return &data.SearchDocument{ObjectID: objectID, RecordID: id, Title: "t", OwnerID: &o, RowVersion: 3, Deleted: true,
		Fields: []data.SearchFieldText{{FieldID: "fld_1", Text: "x"}}, FileFields: []string{"fld_2"}}, nil
}

func TestFilesVisibilityAdapter(t *testing.T) {
	f := &fakeDataVis{}
	var v files.Visibility = filesVisibility{f}
	tg, err := v.UploadTarget(context.Background(), "crm", nil, "customer", "logo")
	require.NoError(t, err)
	assert.Equal(t, &files.Target{ObjectID: "obj_1", FieldID: "fld_1", MaxSize: 10, Accept: []string{"image/*"}}, tg)
	l := files.Link{FileID: uuid.New(), ObjectID: "obj_1", RecordID: uuid.New(), FieldID: "fld_1"}
	ok, err := v.LinksReadable(context.Background(), "crm", nil, []files.Link{l})
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, []data.FileLink{{FileID: l.FileID, ObjectID: l.ObjectID, RecordID: l.RecordID, FieldID: l.FieldID}}, f.gotLinks)
}

func TestSearchVisibilityAdapter(t *testing.T) {
	f := &fakeDataVis{}
	var v search.Visibility = searchVisibility{f}
	sc, err := v.Searchable(context.Background(), "crm", nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []search.Scope{{Object: "customer", ObjectID: "obj_1", Fields: []string{"fld_1"}}}, sc)
	id := uuid.New()
	m, err := v.Visible(context.Background(), "crm", nil, "customer", []uuid.UUID{id})
	require.NoError(t, err)
	assert.Equal(t, "甲", m[id])
	d, err := v.Document(context.Background(), "crm", "obj_1", id)
	require.NoError(t, err)
	assert.Equal(t, int64(3), d.RowVersion)
	assert.True(t, d.Deleted)
	assert.Equal(t, []search.FieldText{{FieldID: "fld_1", Text: "x"}}, d.Fields)
	assert.Equal(t, []string{"fld_2"}, d.FileFields)
	d, err = v.Document(context.Background(), "crm", "gone", id)
	require.NoError(t, err)
	assert.Nil(t, d, "记录已物理删除时返回 nil")
}

type fakeFileOpener struct{}

func (fakeFileOpener) Open(context.Context, string, uuid.UUID, uuid.UUID) (io.ReadCloser, *files.OpenInfo, error) {
	return io.NopCloser(strings.NewReader("x")), &files.OpenInfo{Name: "a.csv", MIME: "text/csv", Size: 1}, nil
}

func (fakeFileOpener) SaveExport(context.Context, string, uuid.UUID, string, string, io.Reader) (uuid.UUID, error) {
	return uuid.Nil, nil
}

func TestDataFileStoreAdapter(t *testing.T) {
	var fs data.FileStore = dataFileStore{fakeFileOpener{}}
	rc, info, err := fs.Open(context.Background(), "crm", uuid.New(), uuid.New())
	require.NoError(t, err)
	rc.Close()
	assert.Equal(t, &data.FileInfo{Name: "a.csv", MIME: "text/csv", Size: 1}, info)
}

func TestLateDataVisibility(t *testing.T) {
	var d dataVisibility
	l := lateDataVis{func() dataVisibility { return d }}
	_, err := l.Searchable(context.Background(), "crm", nil, nil)
	require.Error(t, err, "data 尚未装配时返回 unavailable")
	d = &fakeDataVis{}
	sc, err := l.Searchable(context.Background(), "crm", nil, nil)
	require.NoError(t, err)
	assert.Len(t, sc, 1)
}
