// Port of the deployment form of DSH's LibreOffice Kit binding.
//
// DSH imports the published Kit (`@deepseek-ai/libreoffice-kit`) in-process and
// calls `createConverter`/`openDocument` through koffi FFI plus a private UNO
// loader. A Go Host cannot load JS, koffi, or that loader, so this file drives
// the *same* published Kit through the CLI surface the package publishes
// (`bin: dsoffice` → `lib/cli.js`):
//
//	dsoffice capabilities --json
//	dsoffice render --input <file> --output-dir <fresh directory> [selection]
//	dsoffice convert --input <file> --output <file> [--sheet <name>]
//	dsoffice recalculate --input <workbook> --output <xlsx|ods>
//
// stdout carries exactly one JSON result; a failure writes one
// `{"code": …, "error": …}` line to stderr and exits 1, where `code` is the
// published `ConversionError` category. The results and categories map onto
// the `Kit`/`Converter` seam in index.go, so the provider's admission, caching,
// output reading, limit enforcement, and error classification stay exactly the
// Go port's; only the engine transport differs (PARITY.md).
//
// Kit is located by the deployment knob `ZEOKEEL_OFFICE_KIT` (see
// LoadKitCLIFromEnvironment): the Go binary has no install tree for Node's
// `import.meta.resolve`, and the CLI needs `node` on PATH like PTC
// (PORTING §7/D9).

package officekit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// KitCLIEnvironment names the deployment's Kit CLI: an executable, a Kit
// package root, or a Kit entry script. Unset means this deployment provides no
// LibreOffice Kit, exactly as a DSH deployment without the npm package.
const KitCLIEnvironment = "ZEOKEEL_OFFICE_KIT"

// The published failure categories (`ConversionError` codes). A `code` outside
// this set crosses as the generic category, as DSH's `failureCode` does.
var kitConversionCodes = map[string]bool{
	"input-too-large":    true,
	"output-too-large":   true,
	"invalid-document":   true,
	"unsupported-format": true,
	"invalid-output":     true,
	"timeout":            true,
	"unavailable":        true,
	"failed":             true,
}

// Kit failure categories this file raises on its own.
const (
	// kitCodeTimeout is the Kit's own timeout category.
	kitCodeTimeout = "timeout"
	// kitCodeFailed is the generic category (DSH `failureCode` default).
	kitCodeFailed = "failed"
	// kitCodeUnavailable is the category of a Kit that cannot run here.
	kitCodeUnavailable = "unavailable"
)

// Defaults of one CLI transport.
const (
	// defaultCLIMaxResultBytes bounds one JSON result line; the largest real
	// result (100 rendered images with their manifest fields) is two orders of
	// magnitude below it.
	defaultCLIMaxResultBytes = 1 << 20
	// cliStderrLimit bounds the failure line the CLI writes.
	cliStderrLimit = 64 << 10
	// defaultCLIGrace is how long past the Kit's own deadline the child
	// process may live before the Host stops waiting for it.
	defaultCLIGrace = 10 * time.Second
)

// KitConversionError is one published Kit failure category: DSH's
// `ConversionError` (`code` plus message). `ErrorCode` feeds the provider's
// classification in runOperation, so the code set and the messages are the
// Kit's own.
type KitConversionError struct {
	Code    string
	Message string
	Cause   error
}

func (e *KitConversionError) Error() string     { return e.Message }
func (e *KitConversionError) ErrorCode() string { return e.Code }

// Unwrap exposes the process or transport failure.
func (e *KitConversionError) Unwrap() error { return e.Cause }

// KitCLI is the `Kit` seam over the deployment's Kit CLI. One child process runs
// each operation, so a `Converter` is a protocol handle over the published CLI
// rather than a warm engine; the Kit's own limits, fonts, and error categories
// still apply to every call.
type KitCLI struct {
	// Command is the executable to run: the `dsoffice` bin, or `node` for a
	// Kit entry script.
	Command string
	// Prefix are the arguments before the Kit command (the entry script path
	// when Command is `node`).
	Prefix []string
	// MaxResultBytes bounds one JSON result line (0 uses the default).
	MaxResultBytes int64
	// Grace is added to the Kit's own `timeoutMs` before the child is stopped
	// (0 uses the default); it only protects the Host from a wedged process.
	Grace time.Duration
}

var _ Kit = (*KitCLI)(nil)

// ParseKitCLI resolves one `ZEOKEEL_OFFICE_KIT` value into a transport. The
// value may be:
//
//   - a command name looked up on PATH (`dsoffice`);
//   - a Kit entry script (`.js`/`.mjs`/`.cjs`) run with `node` from PATH;
//   - an executable file;
//   - a directory holding the Kit package or an install prefix
//     (`node_modules/.bin/dsoffice`, `dsoffice`, or `lib/cli.js`).
//
// An empty value reports the package as absent (`ErrKitNotInstalled`); a value
// naming something that is not there reports an unloadable Kit, which the
// provider words as DSH's "could not be loaded" failure.
func ParseKitCLI(value string) (*KitCLI, error) {
	configured := strings.TrimSpace(value)
	if configured == "" {
		return nil, ErrKitNotInstalled
	}
	if !strings.ContainsAny(configured, `/\`) {
		if _, err := exec.LookPath(configured); err != nil {
			return nil, fmt.Errorf("Cannot find the LibreOffice Kit command %q on PATH: %w", configured, err)
		}
		return &KitCLI{Command: configured}, nil
	}
	absolute, err := filepath.Abs(configured)
	if err != nil {
		return nil, fmt.Errorf("Cannot resolve the LibreOffice Kit path %q: %w", configured, err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		return nil, fmt.Errorf("Cannot find the LibreOffice Kit at %s: %w", absolute, err)
	}
	if info.IsDir() {
		return kitFromDirectory(absolute)
	}
	return kitFromFile(absolute)
}

// kitFromDirectory finds a Kit command in a Kit package root or install prefix.
func kitFromDirectory(directory string) (*KitCLI, error) {
	candidates := []string{
		filepath.Join(directory, "node_modules", ".bin", "dsoffice"),
		filepath.Join(directory, "dsoffice"),
		filepath.Join(directory, "lib", "cli.js"),
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		return kitFromFile(candidate)
	}
	return nil, fmt.Errorf("Cannot find a LibreOffice Kit command under %s: no node_modules/.bin/dsoffice, dsoffice, or lib/cli.js", directory)
}

// kitFromFile resolves one Kit file: a Node entry script runs with `node` from
// PATH, anything else must be an executable.
func kitFromFile(path string) (*KitCLI, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".mjs", ".cjs":
		node, err := exec.LookPath("node")
		if err != nil {
			return nil, fmt.Errorf("Cannot run the LibreOffice Kit entry %s: node is not available on PATH: %w", path, err)
		}
		return &KitCLI{Command: node, Prefix: []string{path}}, nil
	}
	if err := executableFile(path); err != nil {
		return nil, err
	}
	return &KitCLI{Command: path}, nil
}

// LoadKitCLIFromEnvironment is the Loader row's default Kit lookup: it reads
// `ZEOKEEL_OFFICE_KIT` and reports the package absent when the variable is
// unset or empty.
func LoadKitCLIFromEnvironment() (LoadedKit, error) {
	kit, err := ParseKitCLI(os.Getenv(KitCLIEnvironment))
	if err != nil {
		return LoadedKit{}, err
	}
	return LoadedKit{Module: kit, ResolveEnginePackage: kit.engineResolver()}, nil
}

// engineResolver anchors engine package resolution at the Kit entry when the
// transport knows it. The CLI resolves its own engine packages, so this is
// metadata for embedders only (DSH's `resolveEnginePackage`).
func (k *KitCLI) engineResolver() EnginePackageResolver {
	if len(k.Prefix) > 0 {
		return CreateEnginePackageResolver(k.Prefix[len(k.Prefix)-1])
	}
	if strings.ContainsAny(k.Command, `/\`) {
		return CreateEnginePackageResolver(k.Command)
	}
	return nil
}

// CreateConverter returns one converter over this Kit.
func (k *KitCLI) CreateConverter(options ConverterOptions) (Converter, error) {
	if err := k.check(); err != nil {
		return nil, NewOfficeKitError(CodeUnavailable, "LibreOffice Kit could not be loaded. "+kitInstallHint, err)
	}
	return &kitCLIConverter{kit: k, options: options}, nil
}

// DiscoverRuntime runs `capabilities --json` and returns its `runtime` member:
// nil info when this Kit reports no engine metadata, DSH's `undefined`.
func (k *KitCLI) DiscoverRuntime(options ConverterOptions) (RuntimeInfo, error) {
	raw, err := k.run(nil, options, []string{"capabilities", "--json"})
	if err != nil {
		return nil, err
	}
	var capabilities struct {
		Runtime json.RawMessage `json:"runtime"`
	}
	if err := json.Unmarshal(raw, &capabilities); err != nil {
		return nil, unreadableKitResult(err)
	}
	if len(capabilities.Runtime) == 0 || string(capabilities.Runtime) == "null" {
		return nil, nil
	}
	var info RuntimeInfo
	if err := json.Unmarshal(capabilities.Runtime, &info); err != nil {
		return nil, unreadableKitResult(err)
	}
	return info, nil
}

// OpenDocument reports the interactive editor unavailable: the published CLI
// surface has no editor entry, so a deployment that provides Kit as a CLI
// cannot open an interactive document (PARITY.md).
func (k *KitCLI) OpenDocument(OfficeEditorRequest, ConverterOptions) (EditorDocument, error) {
	return nil, NewOfficeKitError(CodeUnavailable, "LibreOffice Kit editor is not installed. "+kitInstallHint, nil)
}

// executable is the command to start: a bare name resolved on PATH (which also
// applies PATHEXT on Windows), or the configured path.
func (k *KitCLI) executable() string {
	if !strings.ContainsAny(k.Command, `/\`) {
		if resolved, err := exec.LookPath(k.Command); err == nil {
			return resolved
		}
	}
	return k.Command
}

// check confirms the transport can start on this Host.
func (k *KitCLI) check() error {
	if strings.TrimSpace(k.Command) == "" {
		return errors.New("the LibreOffice Kit command is empty")
	}
	if !strings.ContainsAny(k.Command, `/\`) {
		_, err := exec.LookPath(k.Command)
		return err
	}
	return executableFile(k.Command)
}

// executableFile requires a regular file this Host may execute.
func executableFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("the LibreOffice Kit command %s is not a regular file", path)
	}
	if !isExecutableMode(info.Mode()) {
		return fmt.Errorf("the LibreOffice Kit command %s is not executable", path)
	}
	return nil
}

// grace is how long past the Kit's own deadline the child may live.
func (k *KitCLI) grace() time.Duration {
	if k.Grace > 0 {
		return k.Grace
	}
	return defaultCLIGrace
}

// maxResult bounds one JSON result line.
func (k *KitCLI) maxResult() int64 {
	if k.MaxResultBytes > 0 {
		return k.MaxResultBytes
	}
	return defaultCLIMaxResultBytes
}

// run executes one Kit command and returns its complete JSON result line.
//
// The child is bounded by the Kit's own `timeoutMs` plus `Grace`: the CLI turns
// `--timeout-ms` into the engine deadline, and the bound keeps a wedged Node
// process from hanging the Host. Cancellation (or provider disposal) stops the
// child and settles as the caller's cause, as DSH's converter settles its
// signal.
func (k *KitCLI) run(signal context.Context, options ConverterOptions, args []string) ([]byte, error) {
	if err := k.check(); err != nil {
		return nil, &KitConversionError{Code: kitCodeUnavailable,
			Message: fmt.Sprintf("LibreOffice Kit is not runnable here: %v", err), Cause: err}
	}
	base := signal
	if base == nil {
		base = context.Background()
	}
	deadline := k.grace()
	if options.TimeoutMs > 0 {
		deadline += time.Duration(options.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(base, deadline)
	defer cancel()
	stdout := &boundedBuffer{limit: k.maxResult()}
	stderr := &boundedBuffer{limit: cliStderrLimit}
	argv := append(append([]string{}, k.Prefix...), args...)
	command := exec.CommandContext(ctx, k.executable(), argv...)
	command.Stdout = stdout
	command.Stderr = stderr
	err := command.Run()
	if err != nil {
		if signal != nil && signal.Err() != nil {
			return nil, context.Cause(signal)
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			message := fmt.Sprintf("LibreOffice Kit did not finish within %s.", deadline)
			if options.TimeoutMs > 0 {
				message = fmt.Sprintf("LibreOffice Kit did not finish within %d ms.", options.TimeoutMs)
			}
			return nil, &KitConversionError{Code: kitCodeTimeout, Message: message, Cause: err}
		}
		return nil, kitFailure(err, stderr.encoded())
	}
	if stdout.truncated {
		return nil, &KitConversionError{Code: kitCodeFailed,
			Message: fmt.Sprintf("LibreOffice Kit printed more than %d bytes of JSON output.", k.maxResult())}
	}
	result := bytes.TrimSpace(stdout.encoded())
	if len(result) == 0 {
		return nil, &KitConversionError{Code: kitCodeFailed, Message: "LibreOffice Kit printed no result."}
	}
	return result, nil
}

// kitFailure classifies a failed Kit process from the `{code, error}` line it
// wrote, falling back to the generic category.
func kitFailure(cause error, stderr []byte) error {
	reported := struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}{}
	lines := strings.Split(strings.TrimSpace(string(stderr)), "\n")
	for index := len(lines) - 1; index >= 0; index-- {
		line := strings.TrimSpace(lines[index])
		if line == "" || json.Unmarshal([]byte(line), &reported) != nil {
			continue
		}
		code := reported.Code
		if !kitConversionCodes[code] {
			code = kitCodeFailed
		}
		message := reported.Error
		if message == "" {
			message = "LibreOffice Kit failed."
		}
		return &KitConversionError{Code: code, Message: message, Cause: cause}
	}
	message := strings.TrimSpace(string(stderr))
	if message == "" {
		message = fmt.Sprintf("LibreOffice Kit exited without a result: %v", cause)
	}
	return &KitConversionError{Code: kitCodeFailed, Message: message, Cause: cause}
}

// unreadableKitResult classifies a result line the protocol cannot decode.
func unreadableKitResult(cause error) error {
	return &KitConversionError{Code: kitCodeFailed,
		Message: fmt.Sprintf("The LibreOffice Kit result could not be read: %v", cause), Cause: cause}
}

// kitCLIConverter runs one Kit CLI operation per call.
type kitCLIConverter struct {
	kit     *KitCLI
	options ConverterOptions
}

// Render converts one Office file to PDF (`convert` with a `.pdf` output).
func (c *kitCLIConverter) Render(signal context.Context, inputPath, outputPath string) (ConverterResult, error) {
	return c.convertLike(signal, "convert", inputPath, outputPath, "")
}

// Convert converts one document to the output path's format.
func (c *kitCLIConverter) Convert(signal context.Context, inputPath, outputPath, sheet string) (ConverterResult, error) {
	return c.convertLike(signal, "convert", inputPath, outputPath, sheet)
}

// Recalculate recalculates one workbook into the output path.
func (c *kitCLIConverter) Recalculate(signal context.Context, inputPath, outputPath string) (ConverterResult, error) {
	return c.convertLike(signal, "recalculate", inputPath, outputPath, "")
}

// Dispose releases the converter; the CLI keeps no process between calls.
func (*kitCLIConverter) Dispose() error { return nil }

// convertLike runs `convert` or `recalculate` and reads its result.
func (c *kitCLIConverter) convertLike(signal context.Context, command, inputPath, outputPath, sheet string) (ConverterResult, error) {
	args := []string{command, "--input", inputPath, "--output", outputPath}
	if sheet != "" {
		args = append(args, "--sheet", sheet)
	}
	raw, err := c.kit.run(signal, c.options, append(args, c.limitArgs()...))
	if err != nil {
		return ConverterResult{}, err
	}
	var result struct {
		MissingFonts []string `json:"missingFonts"`
		PageCount    *int     `json:"pageCount"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return ConverterResult{}, unreadableKitResult(err)
	}
	return ConverterResult{PageCount: result.PageCount, MissingFonts: kitFonts(result.MissingFonts)}, nil
}

// RenderImages runs `render --output-dir` and reads the images it wrote.
func (c *kitCLIConverter) RenderImages(signal context.Context, request ConverterImagesRequest) (ConverterImagesResult, error) {
	// The CLI cannot express an empty selection (`--pages` takes `all` or a
	// non-empty list), so the deployment's Kit rejects it; DSH's in-process
	// Kit would return zero images.
	if request.Pages != nil && len(request.Pages) == 0 {
		return ConverterImagesResult{}, &InvalidRequestError{Message: "pages must select at least one page."}
	}
	args := []string{"render", "--input", request.InputPath, "--output-dir", request.OutputDir}
	if len(request.Pages) > 0 {
		selection := make([]string, len(request.Pages))
		for index, page := range request.Pages {
			selection[index] = strconv.Itoa(page)
		}
		args = append(args, "--pages", strings.Join(selection, ","))
	}
	if request.Sheet != "" {
		args = append(args, "--sheet", request.Sheet)
	}
	if request.Range != "" {
		args = append(args, "--range", request.Range)
	}
	if request.DPI > 0 {
		args = append(args, "--dpi", strconv.Itoa(request.DPI))
	}
	if request.MaxPages > 0 {
		args = append(args, "--max-pages", strconv.Itoa(request.MaxPages))
	}
	if request.MaxPixels > 0 {
		args = append(args, "--max-pixels", strconv.FormatInt(request.MaxPixels, 10))
	}
	if request.MaxDimension > 0 {
		args = append(args, "--max-dimension", strconv.Itoa(request.MaxDimension))
	}
	raw, err := c.kit.run(signal, c.options, append(args, c.limitArgs()...))
	if err != nil {
		return ConverterImagesResult{}, err
	}
	var result struct {
		PageCount    int      `json:"pageCount"`
		DPI          int      `json:"dpi"`
		MissingFonts []string `json:"missingFonts"`
		Images       []struct {
			Index      int    `json:"index"`
			Page       *int   `json:"page"`
			Sheet      string `json:"sheet"`
			Range      string `json:"range"`
			Path       string `json:"path"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			ByteLength int64  `json:"byteLength"`
		} `json:"images"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return ConverterImagesResult{}, unreadableKitResult(err)
	}
	images := make([]ConverterImage, 0, len(result.Images))
	for _, image := range result.Images {
		page := 0
		if image.Page != nil {
			page = *image.Page
		}
		images = append(images, ConverterImage{Path: image.Path, Index: image.Index, ByteLength: image.ByteLength,
			Width: image.Width, Height: image.Height, Page: page, Sheet: image.Sheet, Range: image.Range})
	}
	return ConverterImagesResult{Images: images, PageCount: result.PageCount, DPI: result.DPI,
		MissingFonts: kitFonts(result.MissingFonts)}, nil
}

// limitArgs are the converter limits and font settings of the Kit's own
// `ConverterOptions` CLI flags.
func (c *kitCLIConverter) limitArgs() []string {
	args := []string{}
	numeric := func(flag string, value int64) {
		if value > 0 {
			args = append(args, flag, strconv.FormatInt(value, 10))
		}
	}
	numeric("--timeout-ms", c.options.TimeoutMs)
	numeric("--max-input-bytes", c.options.MaxInputBytes)
	numeric("--max-output-bytes", c.options.MaxOutputBytes)
	numeric("--max-image-resolution", int64(c.options.MaxImageResolution))
	numeric("--max-archive-entries", c.options.MaxArchiveEntries)
	numeric("--max-uncompressed-bytes", c.options.MaxUncompressedBytes)
	numeric("--max-font-files", c.options.MaxFontFiles)
	numeric("--max-font-file-bytes", c.options.MaxFontFileBytes)
	numeric("--max-loaded-font-bytes", c.options.MaxLoadedFontBytes)
	for _, directory := range c.options.FontDirectories {
		args = append(args, "--font-directory", directory)
	}
	if len(c.options.FontFallbacks) > 0 {
		if encoded, err := json.Marshal(c.options.FontFallbacks); err == nil {
			args = append(args, "--font-fallbacks", string(encoded))
		}
	}
	return args
}

// kitFonts normalizes an absent list: the Kit always reports an array.
func kitFonts(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// boundedBuffer collects at most limit bytes and records truncation, so one
// oversized process result cannot exhaust the Host's memory.
type boundedBuffer struct {
	limit     int64
	buffer    bytes.Buffer
	truncated bool
}

func (b *boundedBuffer) Write(data []byte) (int, error) {
	remaining := b.limit - int64(b.buffer.Len())
	if remaining <= 0 {
		b.truncated = true
		return len(data), nil
	}
	if int64(len(data)) > remaining {
		b.truncated = true
		_, _ = b.buffer.Write(data[:remaining])
		return len(data), nil
	}
	return b.buffer.Write(data)
}

// encoded is the collected prefix.
func (b *boundedBuffer) encoded() []byte { return b.buffer.Bytes() }
