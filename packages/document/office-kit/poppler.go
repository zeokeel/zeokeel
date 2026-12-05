// Port of DSH packages/document/office-kit/src/poppler.ts.
//
// PDF rasterization with Poppler's `pdfinfo` and `pdftoppm` as short-lived
// subprocesses. The PDF reaches each process through stdin and `pdftoppm`
// returns PNG images through stdout, so no file is shared with the process
// and the subprocess provider's execution world needs no access to Host
// files. Each process receives argv only, never a shell command or a
// caller-supplied path, and is terminated and awaited before its call
// settles.

package officekit

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// PopplerExecutables are the configured Poppler executables: bare PATH names
// or absolute paths in the subprocess execution world.
type PopplerExecutables struct {
	Pdftoppm string `json:"pdftoppm"`
	Pdfinfo  string `json:"pdfinfo"`
}

// PopplerTools are the resolved Poppler executables and the subprocess
// provider that runs them.
type PopplerTools struct {
	Subprocess subprocess.Runtime
	Pdftoppm   string
	Pdfinfo    string
}

const (
	// defaultDPI is used when a request omits `dpi`; equal to the LibreOffice Kit default.
	defaultDPI = 144
	// stderrBytes is the retained stderr tail of one process, kept only as a failure cause.
	stderrBytes = 8192
	// pdfinfoStdoutBytes is the retained pdfinfo stdout tail.
	pdfinfoStdoutBytes = 65536
	// stdinChunkBytes is the bytes written to stdin per write.
	stdinChunkBytes = 65536
	// graceMs is the termination grace for a canceled or timed-out process.
	graceMs = 2000
)

// LocatePoppler locates Poppler where the subprocess provider runs
// processes: the provider must exist and resolve both executables. Only a
// completed lookup that found no executable makes Poppler unavailable; every
// other lookup failure keeps its own error.
func LocatePoppler(ctx cordis.Context, executables PopplerExecutables, signal context.Context) (PopplerTools, error) {
	runtime, ok := cordis.Get(ctx, subprocess.Key)
	if !ok || runtime == nil {
		return PopplerTools{}, NewOfficeKitError(CodeUnavailable, "Poppler rendering requires the subprocess service.", nil)
	}
	lookup := signal
	if lookup == nil {
		lookup = context.Background()
	}
	type found struct {
		path string
		err  error
	}
	results := make(chan found, 1)
	go func() {
		path, err := runtime.ResolveExecutable(lookup, executables.Pdfinfo, nil)
		results <- found{path, err}
	}()
	pdftoppm, err := runtime.ResolveExecutable(lookup, executables.Pdftoppm, nil)
	info := <-results
	if err == nil {
		err = info.err
	}
	if err != nil {
		if aborted := signalErr(signal); aborted != nil {
			return PopplerTools{}, aborted
		}
		if !subprocess.IsSubprocessError(err, subprocess.CodeExecutableNotFound) {
			return PopplerTools{}, err
		}
		return PopplerTools{}, NewOfficeKitError(CodeUnavailable,
			fmt.Sprintf("Poppler was not found: %s Install Poppler or configure poppler executable paths.", err.Error()), err)
	}
	return PopplerTools{Subprocess: runtime, Pdftoppm: pdftoppm, Pdfinfo: info.path}, nil
}

// RenderPdf renders selected PDF pages with Poppler under one deadline. One
// `pdfinfo` reads the page count, then one `pdftoppm -cropbox` renders each
// run of consecutive pages. Page dimensions are checked only after
// rendering, from each PNG header.
func RenderPdf(tools PopplerTools, pdf []byte, operation OfficeOperation, timeoutMs int64, signal context.Context) (OfficeOperationOutput, error) {
	dpi := operation.DPI
	if dpi == 0 {
		dpi = defaultDPI
	}
	if err := checkSelection(operation); err != nil {
		return OfficeOperationOutput{}, err
	}
	if signal == nil {
		signal = context.Background()
	}
	timeout := NewOfficeKitError(CodeTimeout, fmt.Sprintf("Poppler rendering exceeded %d ms.", timeoutMs), nil)
	run, cancel := context.WithTimeoutCause(signal, time.Duration(timeoutMs)*time.Millisecond, timeout)
	defer cancel()
	output, err := renderRuns(tools, pdf, operation, dpi, run)
	if err != nil {
		if run.Err() != nil && signal.Err() == nil {
			return OfficeOperationOutput{}, context.Cause(run)
		}
		return OfficeOperationOutput{}, err
	}
	return output, nil
}

func renderRuns(tools PopplerTools, pdf []byte, operation OfficeOperation, dpi int, run context.Context) (OfficeOperationOutput, error) {
	info, err := runTool(tools, "pdfinfo", []string{"-"}, pdf, run, pdfinfoStdoutBytes, nil)
	if err != nil {
		return OfficeOperationOutput{}, err
	}
	pageCount, err := parsePageCount(info)
	if err != nil {
		return OfficeOperationOutput{}, err
	}
	pages, err := selectPages(operation, pageCount)
	if err != nil {
		return OfficeOperationOutput{}, err
	}
	images := []OfficeImage{}
	remaining := operation.MaxBytes
	for _, span := range contiguousRuns(pages) {
		first, last := span[0], span[1]
		splitter := &pngSplitter{maxBytes: remaining}
		args := []string{"-png", "-cropbox", "-r", strconv.Itoa(dpi), "-f", strconv.Itoa(first), "-l", strconv.Itoa(last), "-"}
		if _, err := runTool(tools, "pdftoppm", args, pdf, run, 0, func(stdout io.Reader) error {
			buffer := make([]byte, 64*1024)
			for {
				n, err := stdout.Read(buffer)
				if n > 0 {
					if perr := splitter.push(buffer[:n]); perr != nil {
						return perr
					}
				}
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
			}
		}); err != nil {
			return OfficeOperationOutput{}, err
		}
		pngs, err := splitter.finish()
		if err != nil {
			return OfficeOperationOutput{}, err
		}
		if len(pngs) != last-first+1 {
			return OfficeOperationOutput{}, NewOfficeKitError(CodeInvalidOutput, fmt.Sprintf("pdftoppm returned %d images for %d pages.", len(pngs), last-first+1), nil)
		}
		for index, image := range pngs {
			page := first + index
			if image.width > operation.MaxDimension || image.height > operation.MaxDimension || int64(image.width)*int64(image.height) > operation.MaxPixels {
				return OfficeOperationOutput{}, NewOfficeKitError(CodeOutputTooLarge, fmt.Sprintf("Page %d rendered at %dx%d px, above maxPixels or maxDimension; reduce DPI or raise the image limits.", page, image.width, image.height), nil)
			}
			remaining -= int64(len(image.png))
			images = append(images, OfficeImage{PNG: image.png, Width: image.width, Height: image.height, Page: page})
		}
	}
	return OfficeOperationOutput{Kind: OutputImages, Images: images, PageCount: &pageCount, DPI: dpi, MissingFonts: []string{}}, nil
}

// checkSelection refuses a selection with more pages than the image limit
// before any process starts.
func checkSelection(operation OfficeOperation) error {
	if operation.Pages != nil && len(operation.Pages) > operation.MaxImages {
		return NewOfficeKitError(CodeOutputTooLarge, "Selected page count exceeds maxImages.", nil)
	}
	return nil
}

// selectPages returns the ascending selected pages of a pageCount-page document.
func selectPages(operation OfficeOperation, pageCount int) ([]int, error) {
	if pageCount < 1 {
		return nil, NewOfficeKitError(CodeInvalidDocument, "The document contains no renderable pages.", nil)
	}
	if operation.Pages == nil {
		if pageCount > operation.MaxImages {
			return nil, NewOfficeKitError(CodeOutputTooLarge, "Selected page count exceeds maxImages; select pages or raise the limit.", nil)
		}
		pages := make([]int, pageCount)
		for i := range pages {
			pages[i] = i + 1
		}
		return pages, nil
	}
	pages := slices.Clone(operation.Pages)
	slices.Sort(pages)
	if len(pages) > 0 && pages[len(pages)-1] > pageCount {
		return nil, NewOfficeKitError(CodeInvalidRequest, fmt.Sprintf("Selected page lies outside the %d-page document.", pageCount), nil)
	}
	return pages, nil
}

// contiguousRuns groups distinct ascending pages into inclusive [first, last]
// ranges of consecutive pages.
func contiguousRuns(pages []int) [][2]int {
	var runs [][2]int
	for _, page := range pages {
		if n := len(runs); n > 0 && runs[n-1][1]+1 == page {
			runs[n-1][1] = page
		} else {
			runs = append(runs, [2]int{page, page})
		}
	}
	return runs
}

var pagesLine = regexp.MustCompile(`(?m)^Pages:\s+(\d+)\s*$`)

// parsePageCount reads the page count from the last `Pages:` line; a
// property value containing a newline can forge an earlier one.
func parsePageCount(stdout string) (int, error) {
	matches := pagesLine.FindAllStringSubmatch(stdout, -1)
	if len(matches) == 0 {
		return 0, NewOfficeKitError(CodeInvalidOutput, "pdfinfo did not report the page count.", nil)
	}
	count, err := strconv.Atoi(matches[len(matches)-1][1])
	if err != nil {
		return 0, NewOfficeKitError(CodeInvalidOutput, "pdfinfo did not report the page count.", err)
	}
	return count, nil
}

type splitPng struct {
	png           []byte
	width, height int
}

// pngSplitter splits concatenated PNG streams at chunk boundaries as bytes
// arrive. Each image is a signature, an IHDR chunk, and further chunks
// through IEND; a chunk header or signature may span reads.
type pngSplitter struct {
	maxBytes    int64
	images      []splitPng
	parts       [][]byte
	header      [8]byte
	headerBytes int
	chunkBytes  int64
	chunkType   string
	inImage     bool
	total       int64
}

func (s *pngSplitter) push(data []byte) error {
	s.total += int64(len(data))
	if s.total > s.maxBytes {
		return NewOfficeKitError(CodeOutputTooLarge, fmt.Sprintf("The rendered images exceed the %d-byte limit.", s.maxBytes), nil)
	}
	offset := 0
	for offset < len(data) {
		if s.chunkBytes > 0 {
			take := int(min(s.chunkBytes, int64(len(data)-offset)))
			s.parts = append(s.parts, slices.Clone(data[offset:offset+take]))
			offset += take
			s.chunkBytes -= int64(take)
			if s.chunkBytes == 0 && s.chunkType == "IEND" {
				s.completeImage()
			}
			continue
		}
		take := min(8-s.headerBytes, len(data)-offset)
		copy(s.header[s.headerBytes:], data[offset:offset+take])
		s.parts = append(s.parts, slices.Clone(data[offset:offset+take]))
		offset += take
		s.headerBytes += take
		if s.headerBytes == 8 {
			if err := s.readHeader(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *pngSplitter) finish() ([]splitPng, error) {
	if len(s.parts) > 0 {
		return nil, NewOfficeKitError(CodeInvalidOutput, "pdftoppm output ended inside a PNG image.", nil)
	}
	return s.images, nil
}

func (s *pngSplitter) readHeader() error {
	s.headerBytes = 0
	if !s.inImage {
		if !bytes.Equal(s.header[:], pngSignature) {
			return NewOfficeKitError(CodeInvalidOutput, "pdftoppm did not produce a PNG image.", nil)
		}
		s.inImage = true
		s.chunkType = ""
		return nil
	}
	length := binary.BigEndian.Uint32(s.header[0:4])
	s.chunkType = string(s.header[4:8])
	s.chunkBytes = int64(length) + 4
	return nil
}

func (s *pngSplitter) completeImage() {
	png := bytes.Join(s.parts, nil)
	s.parts = nil
	s.inImage = false
	image := splitPng{png: png}
	if len(png) >= 24 {
		image.width = int(binary.BigEndian.Uint32(png[16:20]))
		image.height = int(binary.BigEndian.Uint32(png[20:24]))
	}
	s.images = append(s.images, image)
}

// feed writes input to stdin in chunks, then closes it. A write error (such
// as EPIPE after the process stops reading) ends the write; the exit status
// then reports the outcome.
func feed(stdin io.WriteCloser, input []byte) {
	for offset := 0; offset < len(input); offset += stdinChunkBytes {
		if _, err := stdin.Write(input[offset:min(offset+stdinChunkBytes, len(input))]); err != nil {
			break
		}
	}
	_ = stdin.Close()
}

// runTool runs one Poppler process with input on stdin to completion. Text
// stdout is collected up to stdoutBytes, or reader consumes piped stdout
// while stdin is written. It settles only after the provider's managed range
// is empty, including after a reader failure or cancellation.
func runTool(tools PopplerTools, program string, args []string, input []byte, signal context.Context, stdoutBytes int64, reader func(io.Reader) error) (string, error) {
	if err := signalErr(signal); err != nil {
		return "", err
	}
	executable := tools.Pdfinfo
	if program == "pdftoppm" {
		executable = tools.Pdftoppm
	}
	stdout := subprocess.Pipe()
	if reader == nil {
		stdout = subprocess.Collected(subprocess.Collect{MaxBytes: stdoutBytes})
	}
	handle, err := tools.Subprocess.Spawn(subprocess.SpawnSpec{
		// Any directory of the execution world serves; the executable's own
		// directory exists wherever it resolved.
		Argv: append([]string{executable}, args...), Cwd: filepath.Dir(executable), GraceMs: graceMs, Signal: signal,
		Stdio: subprocess.Stdio{
			Stdin:  subprocess.StdinMode{Kind: subprocess.StdinPipe},
			Stdout: stdout,
			Stderr: subprocess.Collected(subprocess.Collect{MaxBytes: stderrBytes}),
		},
	})
	if err != nil {
		return "", err
	}
	feeding := make(chan struct{})
	go func() {
		defer close(feeding)
		feed(handle.Stdin(), input)
	}()
	var readErr error
	if reader != nil {
		readErr = reader(handle.Stdout())
		if readErr != nil {
			// Drain nothing more; terminating ends the writer.
			handle.Terminate()
		}
	}
	outcome, doneErr := handle.Done()
	handle.Terminate()
	_, _ = handle.WaitForExit(nil)
	_ = handle.Stdin().Close()
	if reader != nil {
		_ = handle.Stdout().Close()
	}
	<-feeding
	if readErr != nil {
		if err := signalErr(signal); err != nil {
			return "", err
		}
		return "", readErr
	}
	if doneErr != nil {
		return "", doneErr
	}
	if err := signalErr(signal); err != nil {
		return "", err
	}
	if outcome.ExitCode != nil && *outcome.ExitCode == 0 {
		if collected := handle.Collected().Stdout; collected != nil {
			return collected.ReadFromByte(0).Text, nil
		}
		return "", nil
	}
	stderr := ""
	if collected := handle.Collected().Stderr; collected != nil {
		stderr = collected.ReadFromByte(0).Text
	}
	status := outcome.Signal
	if outcome.ExitCode != nil {
		status = strconv.Itoa(*outcome.ExitCode)
	}
	cause := fmt.Errorf("%s exited with %s: %s", program, status, strings.TrimSpace(stderr))
	// Poppler utilities exit with 1 when they cannot open the PDF file.
	if outcome.ExitCode != nil && *outcome.ExitCode == 1 {
		return "", NewOfficeKitError(CodeInvalidDocument, "Poppler could not open the PDF.", cause)
	}
	return "", NewOfficeKitError(CodeFailed, fmt.Sprintf("%s failed with exit %s.", program, status), cause)
}
