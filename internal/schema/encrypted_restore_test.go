package schema_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/zeokeel/zeokeel/internal/schema"
	st "github.com/zeokeel/zeokeel/internal/schema/schematest"
	"github.com/zeokeel/zeokeel/internal/store"
)

type fakeKeys struct{ apps []string }

func (f *fakeKeys) EnsureAppDataKey(_ context.Context, app string) error {
	f.apps = append(f.apps, app)
	return nil
}

// fakeBlindIndexer 把"密文"的盲索引定义为 fieldID + ":" + 密文（测试只验证调用与写回）。
type fakeBlindIndexer struct{}

func (fakeBlindIndexer) BlindIndex(_ context.Context, app, fieldID, ciphertext string) ([]byte, error) {
	return []byte(fieldID + ":" + ciphertext), nil
}

// 加密字段（第 5.5.10 节）：首次发布生成应用数据密钥；从回收站恢复字段后盲索引由密文重算（backfill_bidx）。
func TestEncryptedFieldPublishAndRestore(t *testing.T) {
	keys := &fakeKeys{}
	a := &svcApp{t: t, actor: uuid.Must(uuid.NewV7()), now: time.Now()}
	a.env, a.svc = newService(t, func(d *schema.Deps) {
		d.Now = func() time.Time { return a.now }
		d.DataKeys = keys
		d.BlindIndexer = fakeBlindIndexer{}
	})
	a.key = newProvisioningApp(t, a.env, a.actor)
	a.names, _ = store.AppNamesFor(a.key)
	if err := a.svc.Provision(context.Background(), a.key, a.actor, ""); err != nil {
		t.Fatal(err)
	}
	enc := st.Join(st.Application, st.Customer+
		"      phone: {type: string, title: 电话, x-zeokeel-type: phone, x-zeokeel-sensitive: true, x-zeokeel-encrypted: true, x-zeokeel-id: "+st.CustPhoneID+"}\n")
	a.publish(enc, schema.PublishOptions{})
	if len(keys.apps) != 1 || keys.apps[0] != a.key {
		t.Fatalf("首次发布应生成数据密钥：%v", keys.apps)
	}
	a.exec(`INSERT INTO `+a.names.Schema+`.customer (created_at, created_by, updated_at, updated_by, name, phone, _bidx_t9q2w7e404)
 VALUES (now(), $1, now(), $1, 'a', 'v1:ct-a', 'x'::bytea), (now(), $1, now(), $1, 'b', NULL, NULL)`, a.actor)
	a.publish(st.Join(st.Application, st.Customer), schema.PublishOptions{})
	a.restore(a.trashItem("column").ID)

	var ba, bb []byte
	a.query(`SELECT (SELECT _bidx_t9q2w7e404 FROM `+a.names.Schema+`.customer WHERE name = 'a'), (SELECT _bidx_t9q2w7e404 FROM `+a.names.Schema+`.customer WHERE name = 'b')`,
		[]any{&ba, &bb})
	if !bytes.Equal(ba, []byte(st.CustPhoneID+":v1:ct-a")) || bb != nil {
		t.Fatalf("恢复后的盲索引 = %q / %q", ba, bb)
	}
	a.assertNoDrift()
}
