// Port of DSH packages/attachment/attachment-local/src/sharp.ts.
//
// DSH lazily loads the native Sharp (libvips) module. The Go port has no
// native image library: header parsing (image.go) is hand-written, pixel
// decoding uses the standard library (PNG, JPEG, GIF) and golang.org/x/image
// (WebP), and encoding produces JPEG (opaque) or PNG (alpha; there is no Go
// WebP encoder). See PARITY.md for the encoder deviations.

package attachmentlocal
