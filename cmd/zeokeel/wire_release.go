package main

// releaseDrafts 返回升级导入的草稿保存者（schema 在平台服务之后构造，ADR-097）；schema 尚未就绪时返回 nil。
func (w *wiring) releaseDrafts() draftImporter {
	if w.schema == nil {
		return nil
	}
	return w.schema
}
