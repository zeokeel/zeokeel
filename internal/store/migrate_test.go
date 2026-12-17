package store

import (
	"errors"
	"testing"
	"testing/fstest"

	platformmigrations "github.com/zeokeel/zeokeel/migrations/platform"
)

func TestLoadMigrations(t *testing.T) {
	fsys := fstest.MapFS{
		"0002_more.up.sql":   {Data: []byte("SELECT 2;")},
		"0001_init.up.sql":   {Data: []byte("SELECT 1;")},
		"README.md":          {Data: []byte("ignored")},
		"0003_x.down.sql":    {Data: []byte("ignored")},
		"embed.go":           {Data: []byte("ignored")},
		"0004_last.up.sql":   {Data: []byte("SELECT 4;")},
		"sub/0005_x.up.sql":  {Data: []byte("not at root")},
		"0003_third.up.sql":  {Data: []byte("SELECT 3;")},
		"0003_third2.up.sql": {Data: []byte("dup")},
	}
	if _, err := LoadMigrations(fsys); err == nil {
		t.Fatal("重复版本应报错")
	}
	delete(fsys, "0003_third2.up.sql")
	ms, err := LoadMigrations(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 4 || ms[0].Version != 1 || ms[0].Name != "init" || ms[3].Version != 4 {
		t.Fatalf("迁移排序/解析错误: %+v", ms)
	}
	if ms[0].Checksum == "" || ms[0].Checksum == ms[1].Checksum {
		t.Fatal("校验和应为内容的 SHA-256")
	}
	delete(fsys, "0003_third.up.sql")
	if _, err := LoadMigrations(fsys); err == nil {
		t.Fatal("版本号不连续应报错")
	}
}

func TestEmbeddedPlatformMigrationsLoad(t *testing.T) {
	ms, err := LoadMigrations(platformmigrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) == 0 || ms[0].Version != 1 {
		t.Fatal("应至少包含 0001")
	}
}

func TestCompareSchemaVersion(t *testing.T) {
	bin := []Migration{{Version: 1, Checksum: "a"}, {Version: 2, Checksum: "b"}}
	cases := []struct {
		name    string
		applied []AppliedMigration
		want    error
	}{
		{"相同", []AppliedMigration{{1, "a"}, {2, "b"}}, nil},
		{"空库", nil, ErrSchemaNotInitialized},
		{"过旧", []AppliedMigration{{1, "a"}}, ErrSchemaTooOld},
		{"同大版本更新", []AppliedMigration{{1, "a"}, {2, "b"}, {3, "c"}}, nil},
		{"更高大版本", []AppliedMigration{{1, "a"}, {2, "b"}, {1000, "c"}}, ErrSchemaTooNew},
		{"校验和不符", []AppliedMigration{{1, "a"}, {2, "x"}}, ErrSchemaChecksum},
	}
	for _, c := range cases {
		err := compareSchemaVersion(bin, c.applied)
		if !errors.Is(err, c.want) && !(c.want == nil && err == nil) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
	if SchemaMajor(999) != 0 || SchemaMajor(1000) != 1 {
		t.Fatal("大版本 = 版本号 / 1000")
	}
}
