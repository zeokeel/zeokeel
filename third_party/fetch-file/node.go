// Port of DSH vendor/fetch-file/src/node.ts.

package fetchfile

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// Options are the fetchFile options.
type Options struct {
	// Download sets `content-disposition`: true → attachment with the file
	// name, false → inline, nil → no header.
	Download *bool
	// OnError receives an unexpected failure answered with HTTP 500.
	OnError func(reason error)
}

// abortError is the signal's cause, or the DOM AbortError text.
func abortError(signal context.Context) error {
	if cause := context.Cause(signal); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return errors.New("The operation was aborted.")
}

func fileURLToPath(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != "file" {
		return "", errors.New("The URL must be of scheme file")
	}
	p := parsed.Path
	if runtime.GOOS == "windows" && len(p) > 2 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p), nil
}

// sniff returns the MIME type detected from the file's leading bytes, or ""
// when the content has no binary signature (file-type returns undefined).
func sniff(head []byte) string {
	detected := http.DetectContentType(head)
	if strings.HasPrefix(detected, "text/") || detected == "application/octet-stream" {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(detected, ";", 2)[0])
}

func response(status int, text string, body io.ReadCloser, header http.Header) *http.Response {
	if header == nil {
		header = http.Header{}
	}
	if body == nil {
		body = http.NoBody
	}
	return &http.Response{Status: http.StatusText(status), StatusCode: status, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: header, Body: body, ContentLength: -1}
}

// FetchFile answers a `file:` URL: 200 with the file body and a content type
// sniffed from its bytes or derived from its name, 404 for a missing path or
// a directory, 403 for denied access, 414 for a name too long, otherwise 500
// (reported to OnError). A cancelled signal fails with its cause.
func FetchFile(signal context.Context, rawURL string, options Options) (*http.Response, error) {
	if signal == nil {
		signal = context.Background()
	}
	if signal.Err() != nil {
		return nil, abortError(signal)
	}
	resp, err := fetchFile(signal, rawURL, options)
	if err == nil {
		return resp, nil
	}
	if signal.Err() != nil {
		return nil, abortError(signal)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR), errors.Is(err, syscall.EISDIR):
		return response(404, "Not Found", nil, nil), nil
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return response(403, "Forbidden", nil, nil), nil
	case errors.Is(err, syscall.ENAMETOOLONG):
		return response(414, "URI Too Long", nil, nil), nil
	}
	if options.OnError != nil {
		options.OnError(err)
	}
	return response(500, "Internal Server Error", nil, nil), nil
}

func fetchFile(signal context.Context, rawURL string, options Options) (*http.Response, error) {
	name, err := fileURLToPath(rawURL)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && info.IsDir() {
		err = &fs.PathError{Op: "read", Path: name, Err: syscall.EISDIR}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	head := make([]byte, 4100)
	n, err := io.ReadFull(file, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		file.Close()
		return nil, err
	}
	if signal.Err() != nil {
		file.Close()
		return nil, abortError(signal)
	}
	filename := path.Base(strings.ReplaceAll(name, `\`, "/"))
	contentType := sniff(head[:n])
	if contentType == "" {
		contentType = mime.TypeByExtension(path.Ext(filename))
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	header := http.Header{"Content-Type": {contentType}}
	if options.Download != nil {
		if *options.Download {
			header.Set("Content-Disposition", "attachment; filename*=UTF-8''"+encodeURIComponent(filename))
		} else {
			header.Set("Content-Disposition", "inline")
		}
	}
	body := struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head[:n]), file), file}
	return response(200, "OK", body, header), nil
}

// encodeURIComponent is JavaScript's encodeURIComponent.
func encodeURIComponent(s string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"
	var b strings.Builder
	for _, c := range []byte(s) {
		if strings.IndexByte(unreserved, c) >= 0 {
			b.WriteByte(c)
		} else {
			b.WriteString("%" + strings.ToUpper(string("0123456789abcdef"[c>>4])+string("0123456789abcdef"[c&15])))
		}
	}
	return b.String()
}
