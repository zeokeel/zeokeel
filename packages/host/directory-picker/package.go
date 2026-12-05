// Package directorypicker is the Go port of DSH packages/host/directory-picker
// (@deepseek-ai/dsh-host-directory-picker): the abstract `ctx.directoryPicker`
// capability seam. It is a seam (DSH exports an abstract Service class), so it
// registers no Loader row; backends live in directory-picker-browse and
// directory-picker-native, and directory-picker-auto chooses between them.
package directorypicker

// PackageName is the DSH package.json name this Go package ports.
const PackageName = "@deepseek-ai/dsh-host-directory-picker"

// TypesEntry is the client-safe `./types` subpath export.
const TypesEntry = PackageName + "/types"
