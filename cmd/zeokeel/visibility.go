package main

// files.Visibility / search.Visibility ← data.Service（注入边 files → data、search → data，第 3.3 节）：
// data 用自己的同构类型，这里逐字段转换。

import (
	"context"
	"io"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/contract"
	"github.com/zeokeel/zeokeel/internal/data"
	"github.com/zeokeel/zeokeel/internal/files"
	"github.com/zeokeel/zeokeel/internal/search"
)

// dataVisibility 是 *data.Service 提供的可见性判定。
type dataVisibility interface {
	UploadTarget(ctx context.Context, app string, p *contract.Principal, object, field string) (*data.FileTarget, error)
	LinksReadable(ctx context.Context, app string, p *contract.Principal, links []data.FileLink) (bool, error)
	Searchable(ctx context.Context, app string, p *contract.Principal, objects []string) ([]data.SearchScope, error)
	Visible(ctx context.Context, app string, p *contract.Principal, object string, ids []uuid.UUID) (map[uuid.UUID]string, error)
	Document(ctx context.Context, app, objectID string, id uuid.UUID) (*data.SearchDocument, error)
}

type filesVisibility struct{ d dataVisibility }

func (v filesVisibility) UploadTarget(ctx context.Context, app string, p *contract.Principal, object, field string) (*files.Target, error) {
	t, err := v.d.UploadTarget(ctx, app, p, object, field)
	if err != nil || t == nil {
		return nil, err
	}
	return &files.Target{ObjectID: t.ObjectID, FieldID: t.FieldID, MaxSize: t.MaxSize, Accept: t.Accept}, nil
}

func (v filesVisibility) LinksReadable(ctx context.Context, app string, p *contract.Principal, links []files.Link) (bool, error) {
	out := make([]data.FileLink, len(links))
	for i, l := range links {
		out[i] = data.FileLink{FileID: l.FileID, ObjectID: l.ObjectID, RecordID: l.RecordID, FieldID: l.FieldID}
	}
	return v.d.LinksReadable(ctx, app, p, out)
}

type searchVisibility struct{ d dataVisibility }

func (v searchVisibility) Searchable(ctx context.Context, app string, p *contract.Principal, objects []string) ([]search.Scope, error) {
	sc, err := v.d.Searchable(ctx, app, p, objects)
	if err != nil {
		return nil, err
	}
	out := make([]search.Scope, len(sc))
	for i, s := range sc {
		out[i] = search.Scope{Object: s.Object, ObjectID: s.ObjectID, Fields: s.Fields}
	}
	return out, nil
}

func (v searchVisibility) Visible(ctx context.Context, app string, p *contract.Principal, object string, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	return v.d.Visible(ctx, app, p, object, ids)
}

func (v searchVisibility) Document(ctx context.Context, app, objectID string, id uuid.UUID) (*search.Document, error) {
	d, err := v.d.Document(ctx, app, objectID, id)
	if err != nil || d == nil {
		return nil, err
	}
	out := &search.Document{ObjectID: d.ObjectID, RecordID: d.RecordID, Title: d.Title, OwnerID: d.OwnerID,
		RowVersion: d.RowVersion, Deleted: d.Deleted, FileFields: d.FileFields}
	for _, f := range d.Fields {
		out.Fields = append(out.Fields, search.FieldText{FieldID: f.FieldID, Text: f.Text})
	}
	return out, nil
}

// lateDataVis 推迟取得 data.Service：files 先于 data 构造（data.Linker 由 files 提供），
// 而 files 的可见性判定由 data 提供，只在请求时调用。
type lateDataVis struct{ get func() dataVisibility }

func (l lateDataVis) svc() (dataVisibility, error) {
	if d := l.get(); d != nil {
		return d, nil
	}
	return nil, contract.Errorf(contract.CodeUnavailable, "数据服务尚未就绪")
}

func (l lateDataVis) UploadTarget(ctx context.Context, app string, p *contract.Principal, object, field string) (*data.FileTarget, error) {
	d, err := l.svc()
	if err != nil {
		return nil, err
	}
	return d.UploadTarget(ctx, app, p, object, field)
}

func (l lateDataVis) LinksReadable(ctx context.Context, app string, p *contract.Principal, links []data.FileLink) (bool, error) {
	d, err := l.svc()
	if err != nil {
		return false, err
	}
	return d.LinksReadable(ctx, app, p, links)
}

func (l lateDataVis) Searchable(ctx context.Context, app string, p *contract.Principal, objects []string) ([]data.SearchScope, error) {
	d, err := l.svc()
	if err != nil {
		return nil, err
	}
	return d.Searchable(ctx, app, p, objects)
}

func (l lateDataVis) Visible(ctx context.Context, app string, p *contract.Principal, object string, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	d, err := l.svc()
	if err != nil {
		return nil, err
	}
	return d.Visible(ctx, app, p, object, ids)
}

func (l lateDataVis) Document(ctx context.Context, app, objectID string, id uuid.UUID) (*data.SearchDocument, error) {
	d, err := l.svc()
	if err != nil {
		return nil, err
	}
	return d.Document(ctx, app, objectID, id)
}

// fileOpener 是 *files.Service 中导入导出用到的方法。
type fileOpener interface {
	Open(ctx context.Context, app string, id, user uuid.UUID) (io.ReadCloser, *files.OpenInfo, error)
	SaveExport(ctx context.Context, app string, user uuid.UUID, name, mime string, r io.Reader) (uuid.UUID, error)
}

// dataFileStore 把 files.Service 适配为 data.FileStore。
type dataFileStore struct{ f fileOpener }

func (s dataFileStore) Open(ctx context.Context, app string, id, user uuid.UUID) (io.ReadCloser, *data.FileInfo, error) {
	rc, info, err := s.f.Open(ctx, app, id, user)
	if err != nil {
		return nil, nil, err
	}
	return rc, &data.FileInfo{Name: info.Name, MIME: info.MIME, Size: info.Size}, nil
}

func (s dataFileStore) SaveExport(ctx context.Context, app string, user uuid.UUID, name, mime string, r io.Reader) (uuid.UUID, error) {
	return s.f.SaveExport(ctx, app, user, name, mime, r)
}
