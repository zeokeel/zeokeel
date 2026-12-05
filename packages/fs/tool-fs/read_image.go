// Port of DSH packages/fs/tool-fs/src/read-image.ts.
//
// The model-facing `read_image` tool commits a PNG/JPEG/WebP/GIF file. A
// path without a file extension is identified from its file signature, while
// the attachment service's full decode stays authoritative. The mounted
// ctx.fs backend owns path resolution and read access; names only declare
// media type. The route gate refuses unknown image capability.

package toolfs

import (
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	"github.com/zeokeel/zeokeel/packages/core/tools"
	dshfs "github.com/zeokeel/zeokeel/packages/fs/fs"
	"github.com/zeokeel/zeokeel/packages/llm/llm"
)

// imageExtensions are the extensions `read_image` accepts.
var imageExtensions = map[string]attachment.ImageMediaType{
	".png":  attachment.MediaPNG,
	".jpg":  attachment.MediaJPEG,
	".jpeg": attachment.MediaJPEG,
	".webp": attachment.MediaWebP,
	".gif":  attachment.MediaGIF,
}

// SniffImageMediaType identifies the media type declared by a supported
// image file signature ("" for other bytes).
func SniffImageMediaType(data []byte) attachment.ImageMediaType {
	has := func(offset int, expected string) bool {
		return len(data) >= offset+len(expected) && string(data[offset:offset+len(expected)]) == expected
	}
	switch {
	case has(0, "\x89PNG\r\n\x1a\n"):
		return attachment.MediaPNG
	case has(0, "\xff\xd8\xff"):
		return attachment.MediaJPEG
	case has(0, "GIF87a") || has(0, "GIF89a"):
		return attachment.MediaGIF
	case has(0, "RIFF") && has(8, "WEBP"):
		return attachment.MediaWebP
	}
	return ""
}

// nodeBasename is Node `path.basename`.
func nodeBasename(path string) string {
	trimmed := strings.TrimRight(filepath.ToSlash(path), "/")
	if trimmed == "" {
		return ""
	}
	if index := strings.LastIndex(trimmed, "/"); index >= 0 {
		return trimmed[index+1:]
	}
	return trimmed
}

// nodeExtname is Node `path.extname`.
func nodeExtname(path string) string {
	base := nodeBasename(path)
	index := strings.LastIndex(base, ".")
	if index <= 0 || base == ".." {
		return ""
	}
	return base[index:]
}

// ImageMediaTypeForPath maps a model-supplied path to its declared image
// media type by extension ("" when the path does not claim an image).
func ImageMediaTypeForPath(filePath string) attachment.ImageMediaType {
	return imageExtensions[strings.ToLower(nodeExtname(filePath))]
}

// ImageDimensions are width and height in pixels.
type ImageDimensions struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ImageReadImage is the image metadata of a read.
type ImageReadImage struct {
	AttachmentID       string           `json:"attachmentId"`
	MediaType          string           `json:"mediaType"`
	Bytes              int              `json:"bytes"`
	Width              int              `json:"width"`
	Height             int              `json:"height"`
	Name               *string          `json:"name,omitempty"`
	OriginalDimensions *ImageDimensions `json:"originalDimensions,omitempty"`
}

// ImageReadValue is the structured outcome declared by the output schema.
type ImageReadValue struct {
	Path  string         `json:"path"`
	Image ImageReadImage `json:"image"`
}

type imagePathMeta struct {
	Path string `json:"path"`
}

// ReadImageArgs are the `read_image` arguments.
type ReadImageArgs struct {
	FilePath string `json:"file_path"`
}

// assertImageCapableRoute requires the exact resolved route to declare
// `image` input explicitly.
func assertImageCapableRoute(ctx cordis.Context, exec *tools.ToolExecution, requestedPath string) error {
	provider, model := "", ""
	if exec.Agent != nil {
		if header := exec.Agent.Session().RequestHeader(); header != nil {
			provider, model = header.Config.Provider, header.Config.Model
		}
		if options := exec.Agent.Options(); options != nil {
			if provider == "" {
				provider = options.Provider
			}
			if model == "" {
				model = options.Model
			}
		}
	}
	runtime, ok := cordis.Get(ctx, llm.Key)
	if provider == "" || model == "" || !ok || runtime == nil {
		return tools.NewToolContextUnavailableError(`cannot read "`+requestedPath+`" as an image: the current model route could not be resolved`, nil)
	}
	active, err := runtime.ResolveModelInfo(exec.Signal, provider, model)
	if err != nil {
		return err
	}
	if active.InputModalities == nil || !slices.Contains(active.InputModalities, llm.ModalityImage) {
		return NewImageInputError(
			fmt.Sprintf(`cannot read "%s" as an image: model "%s" does not declare image input; switch to an image-capable model to read images`, requestedPath, model),
			"MODEL_DOES_NOT_SUPPORT_IMAGES", nil)
	}
	return nil
}

func assertDeploymentAccepts(attachments attachment.AttachmentStore, mediaType attachment.ImageMediaType, displayPath string) error {
	if !slices.Contains(attachments.ImageLimits().MediaTypes, mediaType) {
		return NewImageInputError(fmt.Sprintf(`cannot read "%s": %s images are not accepted by this deployment`, displayPath, mediaType), "IMAGE_UNSUPPORTED_FORMAT", nil)
	}
	return nil
}

// ImageRefFromValue re-brands a structured image outcome into the durable
// attachment reference an image block carries.
func ImageRefFromValue(image ImageReadImage) attachment.ImageAttachmentRef {
	ref := attachment.ImageAttachmentRef{
		AttachmentID: attachment.AttachmentID(image.AttachmentID),
		MediaType:    attachment.ImageMediaType(image.MediaType),
		Bytes:        image.Bytes, Width: image.Width, Height: image.Height,
	}
	if image.Name != nil {
		name := *image.Name
		ref.Name = &name
	}
	if image.OriginalDimensions != nil {
		ref.OriginalDimensions = &attachment.Dimensions{Width: image.OriginalDimensions.Width, Height: image.OriginalDimensions.Height}
	}
	return ref
}

// jsToFixed2 is JS `Number.prototype.toFixed(2)` for finite non-negative
// values: the exact binary value rounds half up (to the larger n).
func jsToFixed2(value float64) string {
	exact := new(big.Rat).SetFloat64(value)
	if exact == nil {
		return fmt.Sprintf("%.2f", value)
	}
	scaled := new(big.Rat).Mul(exact, big.NewRat(100, 1))
	floor := new(big.Int).Quo(scaled.Num(), scaled.Denom())
	remainder := new(big.Rat).Sub(scaled, new(big.Rat).SetInt(floor))
	if remainder.Cmp(big.NewRat(1, 2)) >= 0 {
		floor.Add(floor, big.NewInt(1))
	}
	digits := floor.String()
	for len(digits) < 3 {
		digits = "0" + digits
	}
	return digits[:len(digits)-2] + "." + digits[len(digits)-2:]
}

// FormatImageReadOutput formats an image read as the model-facing envelope
// beside its image block; a downscaled read names the original dimensions
// and the coordinate multiplier.
func FormatImageReadOutput(displayPath string, image ImageReadImage) string {
	scaled := ""
	if image.OriginalDimensions != nil {
		x := jsToFixed2(float64(image.OriginalDimensions.Width) / float64(image.Width))
		y := jsToFixed2(float64(image.OriginalDimensions.Height) / float64(image.Height))
		advice := "multiply coordinates by " + x
		if x != y {
			advice = "multiply x coordinates by " + x + " and y coordinates by " + y
		}
		scaled = fmt.Sprintf(" (downscaled from %dx%d px; %s to locate features in the original file)", image.OriginalDimensions.Width, image.OriginalDimensions.Height, advice)
	}
	return fmt.Sprintf("<path>%s</path>\n<type>image</type>\n<content>\n%s image, %dx%d px, %d bytes%s\n</content>",
		displayPath, image.MediaType, image.Width, image.Height, image.Bytes, scaled)
}

type saveFailureFacts struct {
	displayPath string
	extension   string
	mediaType   attachment.ImageMediaType
	sniffed     bool
}

var sixteenBitPNG = regexp.MustCompile(`(?i)16-bit PNG`)

func saveFailureDetail(code string, message string, limits attachment.ImageAttachmentLimits, facts saveFailureFacts) (string, bool) {
	switch code {
	case "IMAGE_DIMENSION_TOO_LARGE":
		return fmt.Sprintf("at least one image side exceeds the %dpx limit; downscale the image and read the smaller copy", limits.MaxImageDimension), true
	case "IMAGE_TOO_MANY_PIXELS":
		return fmt.Sprintf("the image exceeds the %d-pixel decoded-size limit; downscale the image and read the smaller copy", limits.MaxImagePixels), true
	case "IMAGE_TOO_LARGE", "IMAGES_TOO_LARGE":
		return "the image cannot be stored within the deployment's byte limits; downscale the image and read the smaller copy", true
	case "UNSUPPORTED_IMAGE_TYPE":
		return string(facts.mediaType) + " images are not accepted by this deployment", true
	case "INVALID_IMAGE":
		return "the bytes do not decode as a supported PNG/JPEG/WebP/GIF image; the file may be truncated or corrupt", true
	case "IMAGE_TYPE_MISMATCH":
		if facts.sniffed {
			return fmt.Sprintf("the file signature claims %s, but the bytes decode as a different image format; the file may be corrupt", facts.mediaType), true
		}
		return fmt.Sprintf("the %s extension declares %s, but the bytes use a different image format; rename the file to match its actual format if it is PNG/JPEG/WebP/GIF, or convert it to one of those formats", facts.extension, facts.mediaType), true
	case "ATTACHMENT_WRITE_FAILED":
		if sixteenBitPNG.MatchString(message) {
			return "the 16-bit PNG could not be converted to the normalized 8-bit sRGB form; convert it to an 8-bit PNG/JPEG/WebP and retry", true
		}
	}
	return "", false
}

// saveFailure adds the read path and the next step to one SaveImage
// rejection; an AttachmentError keeps its code with the original as cause.
func saveFailure(err error, attachments attachment.AttachmentStore, facts saveFailureFacts) error {
	var attachmentErr *attachment.AttachmentError
	if !errors.As(err, &attachmentErr) || attachmentErr == nil || attachmentErr.HarnessError == nil {
		return err
	}
	detail, ok := saveFailureDetail(attachmentErr.Code, attachmentErr.Message, attachments.ImageLimits(), facts)
	if !ok {
		return err
	}
	return attachment.NewAttachmentError(`cannot read "`+facts.displayPath+`": `+detail, attachmentErr.Code, err)
}

var imageValueSchema = tools.ValueSchemaSpec{
	Type: "object", AdditionalProperties: tools.Bool(false), Required: true,
	Properties: tools.ParameterSchemaSpec{
		tools.Prop("attachmentId", tools.ValueSchemaSpec{Type: "string", Required: true}),
		tools.Prop("mediaType", tools.ValueSchemaSpec{Type: "string", Enum: []any{"image/png", "image/jpeg", "image/webp", "image/gif"}, Required: true}),
		tools.Prop("bytes", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("width", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("height", tools.ValueSchemaSpec{Type: "integer", Required: true}),
		tools.Prop("name", tools.ValueSchemaSpec{Type: "string"}),
		tools.Prop("originalDimensions", tools.ValueSchemaSpec{
			Type: "object", AdditionalProperties: tools.Bool(false),
			Properties: tools.ParameterSchemaSpec{
				tools.Prop("width", tools.ValueSchemaSpec{Type: "integer", Required: true}),
				tools.Prop("height", tools.ValueSchemaSpec{Type: "integer", Required: true}),
			},
		}),
	},
}

// applyReadImageTool registers `read_image` into the attachments-gated
// scope p.ctx.
func (p *plugin) applyReadImageTool() error {
	definition, err := tools.DefineTool(tools.DefineToolOptions[ReadImageArgs, ImageReadValue]{
		Name: "read_image",
		Description: "Read a PNG/JPEG/WebP/GIF file and return the image itself. " +
			"Large images are downscaled automatically; do not install image libraries or create thumbnails to inspect an image.",
		Parameters: tools.ParameterSchemaSpec{
			tools.Prop("file_path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Path to the image file, resolved by the filesystem backend."}),
		},
		Output: tools.DefineToolOutput[ReadImageArgs, ImageReadValue]{
			Schema: tools.ValueSchemaSpec{
				Type: "object", AdditionalProperties: tools.Bool(false),
				Properties: tools.ParameterSchemaSpec{
					tools.Prop("path", tools.ValueSchemaSpec{Type: "string", Required: true, Description: "Canonical absolute path in the filesystem execution world."}),
					tools.Prop("image", imageValueSchema),
				},
			},
			Render: func(_ ReadImageArgs, value ImageReadValue) []llm.ContentBlock {
				return []llm.ContentBlock{
					llm.TextBlock(FormatImageReadOutput(value.Path, value.Image)),
					llm.ImageBlock(ImageRefFromValue(value.Image)),
				}
			},
			PresentationMeta: func(_ ReadImageArgs, value ImageReadValue) any { return imagePathMeta{Path: value.Path} },
		},
		IsConcurrencySafe: func(ReadImageArgs) bool { return true },
		Execute: func(args ReadImageArgs, exec *tools.ToolExecution) (ImageReadValue, error) {
			if strings.TrimSpace(args.FilePath) == "" {
				return ImageReadValue{}, tools.NewToolArgsError([]string{"file_path must be a non-empty string"})
			}
			extension := strings.ToLower(nodeExtname(args.FilePath))
			declared := ImageMediaTypeForPath(args.FilePath)
			if declared == "" && extension != "" {
				return ImageReadValue{}, NewImageInputError(
					fmt.Sprintf(`cannot read "%s": the %s extension does not declare a supported image format; read_image accepts PNG/JPEG/WebP/GIF files, including extension-less files in those formats`, args.FilePath, extension),
					"IMAGE_UNSUPPORTED_FORMAT", nil)
			}
			attachments, ok := cordis.Get(p.ctx, attachment.Key)
			if !ok || attachments == nil {
				return ImageReadValue{}, tools.NewToolContextUnavailableError(`cannot read "`+args.FilePath+`" as an image: no attachment service is mounted`, nil)
			}
			if declared != "" {
				if err := assertDeploymentAccepts(attachments, declared, args.FilePath); err != nil {
					return ImageReadValue{}, err
				}
			}
			if err := assertImageCapableRoute(p.ctx, exec, args.FilePath); err != nil {
				return ImageReadValue{}, err
			}
			fs, err := p.fs()
			if err != nil {
				return ImageReadValue{}, err
			}
			target, info, err := resolveRegularReadTarget(p.ctx, fs, exec, args.FilePath)
			if err != nil {
				return ImageReadValue{}, err
			}
			limits := attachments.ImageLimits()
			byteCap := min(limits.MaxImageBytes, limits.MaxMessageImageBytes)
			data, err := fs.ReadBytes(exec.Signal, target, int64(byteCap))
			if err != nil {
				return ImageReadValue{}, err
			}
			mediaType := declared
			if mediaType == "" {
				mediaType = SniffImageMediaType(data)
			}
			if mediaType == "" {
				return ImageReadValue{}, NewImageInputError(
					fmt.Sprintf(`cannot read "%s": the file content is not a supported image format; read_image accepts PNG/JPEG/WebP/GIF`, target.DisplayPath),
					"IMAGE_UNSUPPORTED_FORMAT", nil)
			}
			if declared == "" {
				if err := assertDeploymentAccepts(attachments, mediaType, target.DisplayPath); err != nil {
					return ImageReadValue{}, err
				}
			}
			name := nodeBasename(target.DisplayPath)
			ref, err := attachments.SaveImage(attachment.SaveImageAttachment{Data: data, MediaType: mediaType, Name: &name})
			if err != nil {
				return ImageReadValue{}, saveFailure(err, attachments, saveFailureFacts{
					displayPath: target.DisplayPath, extension: extension, mediaType: mediaType, sniffed: declared == "",
				})
			}
			dshfs.EmitObserved(p.ctx, target, dshfs.FsObservation{Kind: "present", Version: info.Version}, exec)
			image := ImageReadImage{
				AttachmentID: string(ref.AttachmentID), MediaType: string(ref.MediaType),
				Bytes: ref.Bytes, Width: ref.Width, Height: ref.Height,
			}
			if ref.Name != nil {
				refName := *ref.Name
				image.Name = &refName
			}
			if ref.OriginalDimensions != nil {
				image.OriginalDimensions = &ImageDimensions{Width: ref.OriginalDimensions.Width, Height: ref.OriginalDimensions.Height}
			}
			return ImageReadValue{Path: fs.ProcessPath(target), Image: image}, nil
		},
		PresentCall: func(args ReadImageArgs) tools.ToolCallView {
			return tools.GenericCallView{
				Title: "Read image " + args.FilePath, Kind: tools.KindRead,
				Locations: []tools.FileLocation{{Path: args.FilePath}},
			}
		},
	})
	if err != nil {
		return err
	}
	return p.register(definition)
}
