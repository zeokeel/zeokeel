// Command zksyso embeds a Windows icon into an executable's resource section.
//
// `go build` on a Windows target picks up every `.syso` file in the main
// package's directory: the linker reads the object and places its sections into
// the image. The Windows loader then finds the icon resource Explorer draws.
//
// The Wails CLI's `generate syso` does this too, but it builds a tool from its
// own module (`go install …@version`), which needs npm-registry-free but still
// network access. This writer needs nothing: it turns the `.ico` that
// `make icons` already rendered from logo/*.svg into a resource object, so the
// icon always comes from the artwork in the repository and never from a
// checked-in binary.
//
// Usage:
//
//	zksyso -icon build/icons/zeokeel.ico -out apps/desktop/zeokeel_windows_amd64.syso -arch amd64
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/zeokeel/zeokeel/packages/util/ico"
)

func main() {
	icon := flag.String("icon", "", "path to the .ico rendered from logo/*.svg (required)")
	out := flag.String("out", "", "path of the .syso to write (required)")
	arch := flag.String("arch", "amd64", "target architecture the object is written for")
	flag.Parse()
	if *icon == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "zksyso: -icon and -out are required")
		flag.Usage()
		os.Exit(2)
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "zksyso: %v\n", err)
		os.Exit(1)
	}
	if err := ico.WriteSyso(*icon, *out, *arch); err != nil {
		fmt.Fprintf(os.Stderr, "zksyso: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("zksyso: %s <- %s (%s)\n", *out, *icon, *arch)
}
