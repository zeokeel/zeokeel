// Package browserext 内嵌浏览器插件源文件，供平台提供安装包下载（第 20.6.5 节，ADR-194）。
//
// 平台启动时在内存中打成 zip，经 GET /browser/extension.zip 提供；员工解压后在 Chrome / Edge
// 的“扩展程序 → 开发者模式 → 加载已解压的扩展程序”中选择解压目录即可安装。
package browserext

import (
	"archive/zip"
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"sync"
)

//go:embed manifest.json README.md src icons
var files embed.FS

var (
	zipOnce sync.Once
	zipData []byte
	zipErr  error
)

// Version 返回内嵌插件的版本号（manifest.json 的 version）。
func Version() string {
	raw, err := files.ReadFile("manifest.json")
	if err != nil {
		return ""
	}
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	return m.Version
}

// Zip 返回插件安装包（首次调用时生成并缓存）。
func Zip() ([]byte, error) {
	zipOnce.Do(func() { zipData, zipErr = buildZip() })
	return zipData, zipErr
}

func buildZip() ([]byte, error) { return buildZipWith(nil) }

// buildZipWith 打包内嵌文件；override 中的路径用给定内容替换（签名包写入公钥与更新地址的 manifest）。
func buildZipWith(override map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, ok := override[path]
		if !ok {
			if b, err = files.ReadFile(path); err != nil {
				return err
			}
		}
		w, err := zw.Create(path)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("打包浏览器插件: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("打包浏览器插件: %w", err)
	}
	return buf.Bytes(), nil
}
