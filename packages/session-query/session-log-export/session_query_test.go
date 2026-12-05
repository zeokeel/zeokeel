// Go-only: the export routes read the ported session-query engine.

package sessionlogexport

import (
	"context"
	"reflect"
	"testing"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/core/session"
	sessionquery "github.com/zeokeel/zeokeel/packages/session-query/session-query"
	sessionprojection "github.com/zeokeel/zeokeel/packages/session/session-projection"
	harnesserror "github.com/zeokeel/zeokeel/packages/util/error"
)

func TestLineageNodesKeepHeadersAndNesting(t *testing.T) {
	leaf := &sessionquery.SessionLineageNode{Session: sessionquery.SessionRecord{Header: session.SessionHeader{ID: "leaf"}}, Descendants: []*sessionquery.SessionLineageNode{}}
	child := &sessionquery.SessionLineageNode{Session: sessionquery.SessionRecord{Header: session.SessionHeader{ID: "child"}}, Descendants: []*sessionquery.SessionLineageNode{leaf}}
	got := lineageNodes([]*sessionquery.SessionLineageNode{child, nil})
	want := []SessionLineageNode{{Header: session.SessionHeader{ID: "child"}, Descendants: []SessionLineageNode{{Header: session.SessionHeader{ID: "leaf"}, Descendants: []SessionLineageNode{}}}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestResolvesThePortedSessionQueryEngine(t *testing.T) {
	root := cordis.Root()
	t.Cleanup(func() { _ = root.DisposeAll() })
	for _, plugin := range []cordis.Plugin{session.Plugin{}, sessionprojection.Plugin{}} {
		if _, err := root.Plugin(plugin, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := sessionQueryOf(root); ok {
		t.Fatal("resolved a missing service")
	}
	engine, err := sessionquery.NewSessionQueryEngine(root, sessionquery.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Provide(); err != nil {
		t.Fatal(err)
	}
	query, ok := sessionQueryOf(root)
	if !ok {
		t.Fatal("engine not resolved")
	}
	_, err = query.ReadSessionEvents("missing")
	if code, _ := harnesserror.CodeOf(err); code != string(sessionquery.CodeSessionNotFound) {
		t.Fatalf("%v", err)
	}
	if _, err := query.TraceSessionDescendants(context.Background(), "missing"); err == nil {
		t.Fatal("traced a missing session")
	}
}
