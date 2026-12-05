// Package deps 只用来把移植所需的第三方依赖固定在 go.mod 里（并行移植时 agent 不改 go.mod）。
// 允许的依赖与用途见 docs/PORTING.md §3。不要在产品代码里 import 本包。
package deps

import (
	_ "github.com/creack/pty"
	_ "github.com/klauspost/compress/zstd"
	_ "github.com/zeokeel/zeokeel-rig"
	_ "golang.org/x/image/webp"
	_ "golang.org/x/net/idna"
	_ "golang.org/x/sys/unix"
	_ "golang.org/x/text/collate"
	_ "golang.org/x/text/encoding/htmlindex"
	_ "golang.org/x/text/unicode/norm"
	_ "modernc.org/sqlite"
)
