// Port of DSH packages/experimental/deepseek-chat-import/src/protocol.ts.
//
// Route constants shared by the Host route and the browser uploader.

package deepseekchatimport

// UploadPath is the absolute route below `/api` that receives one export
// archive.
const UploadPath = "/api/deepseek-chat-import/archive"

// UploadRoute is the browser-relative form of UploadPath; the page resolves
// it against its document base so a path-prefixing proxy keeps working.
const UploadRoute = "api/deepseek-chat-import/archive"
