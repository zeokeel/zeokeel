// Go-only test doubles: a scripted Poppler subprocess runtime and a scripted
// LibreOffice Kit (DSH tests mock both).

package officekit

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// testPng is a minimal PNG stream: signature, IHDR, IEND.
func testPng(width, height int) []byte {
	var b bytes.Buffer
	b.Write(pngSignature)
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], uint32(width))
	binary.BigEndian.PutUint32(ihdr[4:], uint32(height))
	chunk := func(kind string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(kind)
		b.Write(data)
		b.Write([]byte{0, 0, 0, 0})
	}
	chunk("IHDR", ihdr)
	chunk("IEND", nil)
	return b.Bytes()
}

type textReader string

func (r textReader) ReadFromByte(int64) subprocess.OutputRead {
	return subprocess.OutputRead{Text: string(r)}
}

type fakeHandle struct {
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	out     textReader
	err     textReader
	exit    int
	done    chan struct{}
	stopped chan struct{}
	once    sync.Once
}

func (h *fakeHandle) Stdin() io.WriteCloser                     { return h.stdin }
func (h *fakeHandle) Stdout() io.ReadCloser                     { return h.stdout }
func (h *fakeHandle) Stderr() io.ReadCloser                     { return nil }
func (h *fakeHandle) Control() io.ReadWriteCloser               { return nil }
func (h *fakeHandle) Settled() <-chan struct{}                  { return h.done }
func (h *fakeHandle) Terminate()                                { h.once.Do(func() { close(h.stopped) }) }
func (h *fakeHandle) WaitForExit(context.Context) (bool, error) { <-h.done; return true, nil }
func (h *fakeHandle) Collected() subprocess.CollectedOutputs {
	return subprocess.CollectedOutputs{Stdout: h.out, Stderr: h.err}
}
func (h *fakeHandle) Done() (subprocess.Outcome, error) {
	<-h.done
	code := h.exit
	return subprocess.Outcome{ExitCode: &code}, nil
}

// fakePoppler scripts pdfinfo/pdftoppm.
type fakePoppler struct {
	mu      sync.Mutex
	pages   int
	info    string
	missing string
	argv    [][]string
	width   int
	hang    bool
}

func (*fakePoppler) TerminalEnvironment(context.Context) (subprocess.TerminalEnvironment, error) {
	return subprocess.TerminalEnvironment{}, nil
}
func (*fakePoppler) SpawnTerminal(subprocess.TerminalSpawnSpec) (subprocess.TerminalHandle, error) {
	return nil, errors.New("unsupported")
}
func (p *fakePoppler) ResolveExecutable(_ context.Context, command string, _ map[string]string) (string, error) {
	if command == p.missing {
		return "", subprocess.NewExecutableNotFoundError(fmt.Sprintf("Executable not found: %s.", command), nil)
	}
	return "/usr/bin/" + filepath.Base(command), nil
}

func (p *fakePoppler) Spawn(spec subprocess.SpawnSpec) (subprocess.Handle, error) {
	p.mu.Lock()
	p.argv = append(p.argv, spec.Argv)
	p.mu.Unlock()
	inR, inW := io.Pipe()
	h := &fakeHandle{stdin: inW, done: make(chan struct{}), stopped: make(chan struct{})}
	go func() { _, _ = io.Copy(io.Discard, inR) }()
	program := filepath.Base(spec.Argv[0])
	if program == "pdfinfo" {
		text := p.info
		if text == "" {
			text = "Title: x\nPages:          " + strconv.Itoa(p.pages) + "\nEncrypted: no\n"
		}
		h.out = textReader(text)
		go func() {
			if p.hang {
				select {
				case <-h.stopped:
				case <-spec.Signal.Done():
				}
				h.exit = 143
			}
			close(h.done)
		}()
		return h, nil
	}
	outR, outW := io.Pipe()
	h.stdout = outR
	first, last := 0, 0
	for i, arg := range spec.Argv {
		if arg == "-f" {
			first, _ = strconv.Atoi(spec.Argv[i+1])
		}
		if arg == "-l" {
			last, _ = strconv.Atoi(spec.Argv[i+1])
		}
	}
	go func() {
		defer close(h.done)
		for page := first; page <= last; page++ {
			if _, err := outW.Write(testPng(p.width+page, 10)); err != nil {
				break
			}
		}
		_ = outW.Close()
	}()
	return h, nil
}

// fakeKit is a scripted LibreOffice Kit whose converter writes a PDF.
type fakeKit struct {
	mu         sync.Mutex
	converters int
	renders    int
	options    []ConverterOptions
	fail       error
	block      chan struct{}
}

type fakeConverter struct{ kit *fakeKit }

func (k *fakeKit) CreateConverter(options ConverterOptions) (Converter, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.converters++
	k.options = append(k.options, options)
	return &fakeConverter{kit: k}, nil
}
func (*fakeKit) DiscoverRuntime(ConverterOptions) (RuntimeInfo, error) {
	return RuntimeInfo{"engine": "fake"}, nil
}
func (*fakeKit) OpenDocument(OfficeEditorRequest, ConverterOptions) (EditorDocument, error) {
	return nil, errors.New("unsupported")
}

func (c *fakeConverter) Render(signal context.Context, _, outputPath string) (ConverterResult, error) {
	c.kit.mu.Lock()
	c.kit.renders++
	fail, block := c.kit.fail, c.kit.block
	c.kit.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-signal.Done():
			return ConverterResult{}, context.Cause(signal)
		}
	}
	if fail != nil {
		return ConverterResult{}, fail
	}
	return ConverterResult{MissingFonts: []string{"Missing Serif"}}, os.WriteFile(outputPath, []byte("%PDF-1.7\n%%EOF\n"), 0o600)
}
func (c *fakeConverter) Convert(_ context.Context, _, outputPath, _ string) (ConverterResult, error) {
	return ConverterResult{MissingFonts: []string{}}, os.WriteFile(outputPath, []byte("converted"), 0o600)
}
func (c *fakeConverter) Recalculate(_ context.Context, _, outputPath string) (ConverterResult, error) {
	return ConverterResult{MissingFonts: []string{}}, os.WriteFile(outputPath, []byte("recalculated"), 0o600)
}
func (c *fakeConverter) RenderImages(context.Context, ConverterImagesRequest) (ConverterImagesResult, error) {
	return ConverterImagesResult{}, errors.New("unsupported")
}
func (*fakeConverter) Dispose() error { return nil }

func (k *fakeKit) lookup() KitLookup {
	return func() (LoadedKit, error) {
		return LoadedKit{Module: k, ResolveEnginePackage: func(name string) (string, error) { return "/kit/" + name, nil }}, nil
	}
}

type kitCodeError struct{ code, message string }

func (e *kitCodeError) Error() string     { return e.message }
func (e *kitCodeError) ErrorCode() string { return e.code }
