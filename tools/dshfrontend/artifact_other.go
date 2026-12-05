// 平台相关的文件身份（其余平台）：没有与 DSH (mtimeMs, ctimeMs) 同口径的 stat
// 字段，收集时不写 artifact.json，运行期退回内容摘要（见 client/modules PARITY）。

//go:build !linux && !darwin

package main

// artifactIdentity reports that this platform has no DSH-shaped identity.
func artifactIdentity(string) (artifactRecord, bool) { return artifactRecord{}, false }
