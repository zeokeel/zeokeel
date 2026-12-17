package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5"

	"github.com/zeokeel/zeokeel/internal/config"
	"github.com/zeokeel/zeokeel/internal/crypto"
	"github.com/zeokeel/zeokeel/internal/store"
)

// runRotateKEK 执行 zeokeel rotate-kek（第 4.4 节）：新 KEK 必须已作为版本号最大的一项列在 security.kek_files 中
// （全部实例已滚动更新为同时含新旧版本的配置）；在一个事务中把 kek_version 不是该版本的 DEK 解密后用新 KEK 重新包裹。
// DEK 本身不变，因此不需要重新加密数据。
func runRotateKEK(ctx context.Context, w io.Writer, cfg *config.Config, newKEKFile string) error {
	ring, err := kekRing(cfg)
	if err != nil {
		return err
	}
	newKEK, err := crypto.LoadKEKFile(newKEKFile)
	if err != nil {
		return fmt.Errorf("读取新 KEK: %w", err)
	}
	v := ring.CurrentVersion()
	target, err := crypto.NewKEKRing(map[int][]byte{v: newKEK})
	if err != nil {
		return err
	}
	if err := sameKEK(ring, target); err != nil {
		return err
	}
	pools, err := openConfigPools(ctx, cfg, "rotate-kek")
	if err != nil {
		return err
	}
	defer pools.Close()
	n := 0
	err = store.InTx(ctx, pools.Runtime, store.TxOptions{Role: store.RolePlatformRW, Session: store.SystemSession("")},
		func(ctx context.Context, tx pgx.Tx) error {
			n = 0
			keys, err := store.ListDataKeys(ctx, tx)
			if err != nil {
				return err
			}
			for _, k := range keys {
				if k.KEKVersion == v {
					continue
				}
				dek, err := ring.OpenDataKey(crypto.DataKeyRecord{ID: k.ID, Purpose: k.Purpose, Ciphertext: k.Ciphertext, KEKVersion: k.KEKVersion})
				if err != nil {
					return fmt.Errorf("解密数据密钥 %s（kek_version %d）: %w", k.ID, k.KEKVersion, err)
				}
				rec, err := target.WrapDataKey(k.ID, k.Purpose, dek)
				if err != nil {
					return err
				}
				if err := store.RewrapDataKey(ctx, tx, k.ID, rec.Ciphertext, rec.KEKVersion); err != nil {
					return err
				}
				n++
			}
			return nil
		})
	if err != nil {
		return fmt.Errorf("轮换 KEK（未做任何修改）: %w", err)
	}
	if n == 0 {
		fmt.Fprintf(w, "全部数据密钥已使用 KEK 版本 %d，无需轮换\n", v)
		return nil
	}
	fmt.Fprintf(w, "已用 KEK 版本 %d 重新加密 %d 个数据密钥。确认 platform.data_key 中不再有旧版本后，再滚动更新配置删除旧 KEK\n", v, n)
	return nil
}

// sameKEK 确认配置中版本号最大的 KEK 就是 --new-kek-file 中的 KEK：用前者包裹一个探针密钥，再用后者解开。
func sameKEK(configured, target *crypto.KEKRing) error {
	probe, _, err := configured.GenerateDataKey("rotate_kek_probe", "probe")
	if err != nil {
		return err
	}
	if _, err := target.OpenDataKey(probe); err != nil {
		if errors.Is(err, crypto.ErrUnknownKEKVersion) {
			return err
		}
		return fmt.Errorf("--new-kek-file 与配置 security.kek_files 中版本号最大的 KEK（版本 %d）不一致："+
			"请先把新 KEK 以更大的版本号加入 security.kek_files 并滚动更新全部实例", configured.CurrentVersion())
	}
	return nil
}
