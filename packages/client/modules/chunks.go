// Port of DSH packages/client/modules/src/chunks.ts.
//
// Package-local chunk file names shared by the client build preset, the Host
// chunk route, the browser module system, the publication closure check, and
// the WebWorker packer.

package modules

import "regexp"

// ClientChunkFile is the file name of one package-local chunk emitted beside a
// package's Client entry: `client.<name>.js`.
var ClientChunkFile = regexp.MustCompile(`^client\.[A-Za-z0-9][A-Za-z0-9._-]*\.js$`)
