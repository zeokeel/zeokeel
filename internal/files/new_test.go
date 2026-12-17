package files

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNewValidation(t *testing.T) {
	ls, _ := NewLocalStore(t.TempDir())
	ok := Deps{DB: &pgxpool.Pool{}, Store: ls, Signer: testSigner(t), Visibility: &fakeVis{}}
	if _, err := New(ok); err != nil {
		t.Fatal(err)
	}
	bad := ok
	bad.Signer = nil
	if _, err := New(bad); err == nil {
		t.Error("缺少 Signer 应报错")
	}
	bad = ok
	bad.PublicURL = "not a url"
	if _, err := New(bad); err == nil {
		t.Error("public_url 无效应报错")
	}
	if _, err := NewLocalStore(""); err == nil {
		t.Error("目录为空应报错")
	}
}

func TestHandlerBadPath(t *testing.T) {
	ls, _ := NewLocalStore(t.TempDir())
	s, err := New(Deps{DB: &pgxpool.Pool{}, Store: ls, Signer: testSigner(t), Visibility: &fakeVis{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"/files/crm/not-a-uuid", "/files/BAD!/01937a2b-4c5d-7e6f-8a9b-0c1d2e3f4a5b", "/files/crm"} {
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, u, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", u, w.Code)
		}
	}
	// 令牌无效时 401（不访问数据库）。
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/files/crm/01937a2b-4c5d-7e6f-8a9b-0c1d2e3f4a5b", nil))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("无令牌: %d", w.Code)
	}
}
