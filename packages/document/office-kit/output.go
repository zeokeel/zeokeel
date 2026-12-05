// Port of DSH packages/document/office-kit/src/output.ts.
//
// Read only bounded, regular output files created inside a private task
// directory.

package officekit

import (
	"bytes"
	"context"
	"io"
	"os"
	"regexp"
	"strings"
)

var pngSignature = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}

var pdfHeader = regexp.MustCompile(`^%PDF-\d\.\d`)

func signalErr(signal context.Context) error {
	if signal == nil {
		return nil
	}
	if signal.Err() != nil {
		return context.Cause(signal)
	}
	return nil
}

// ReadOutput refuses missing, link-shaped, oversized, and truncated output and
// returns complete bytes independent of the scratch file.
func ReadOutput(path string, limit int64, signal context.Context) ([]byte, error) {
	if err := signalErr(signal); err != nil {
		return nil, err
	}
	entry, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, NewOfficeKitError(CodeInvalidOutput, "The converter output is not a regular file.", nil)
	}
	file, err := openNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, NewOfficeKitError(CodeInvalidOutput, "The converter output is not a regular file.", nil)
	}
	if info.Size() > limit {
		return nil, NewOfficeKitError(CodeOutputTooLarge, "The converter output exceeds its byte limit.", nil)
	}
	buffer := make([]byte, info.Size()+1)
	length := 0
	for length < len(buffer) {
		if err := signalErr(signal); err != nil {
			return nil, err
		}
		n, err := file.Read(buffer[length:])
		length += n
		if err == io.EOF || (n == 0 && err == nil) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if err := signalErr(signal); err != nil {
		return nil, err
	}
	if int64(length) > limit {
		return nil, NewOfficeKitError(CodeOutputTooLarge, "The converter output exceeds its byte limit.", nil)
	}
	if int64(length) != info.Size() {
		return nil, NewOfficeKitError(CodeInvalidOutput, "The converter output changed while it was read.", nil)
	}
	return buffer[:length], nil
}

// ReadPdf refuses missing, link-shaped, oversized, truncated, and non-PDF
// output.
func ReadPdf(path string, limit int64, signal context.Context) ([]byte, error) {
	pdf, err := ReadOutput(path, limit, signal)
	if err != nil {
		return nil, err
	}
	head := pdf[:min(8, len(pdf))]
	tail := pdf[max(0, len(pdf)-1024):]
	if !pdfHeader.Match(head) || !strings.HasSuffix(strings.TrimRight(string(tail), " \t\r\n\f\v"), "%%EOF") {
		return nil, NewOfficeKitError(CodeInvalidOutput, "The converter did not produce a complete PDF.", nil)
	}
	return pdf, nil
}

// ReadPng refuses missing, link-shaped, oversized, and non-PNG image output.
func ReadPng(path string, limit int64, signal context.Context) ([]byte, error) {
	png, err := ReadOutput(path, limit, signal)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(png, pngSignature) {
		return nil, NewOfficeKitError(CodeInvalidOutput, "The converter did not produce a PNG image.", nil)
	}
	return png, nil
}
