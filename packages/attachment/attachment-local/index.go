// Port of DSH packages/attachment/attachment-local/src/index.ts.
//
// Local durable attachment backend rooted below the harness home: provides
// the `attachments` service (attachment.Key).

package attachmentlocal

import (
	"context"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sync"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/attachment/attachment"
	homepaths "github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// Defaults (DSH DEFAULT_* constants).
const (
	DefaultMaxImageBytes               = 50 * 1024 * 1024
	DefaultMaxImagesPerMessage         = 20
	DefaultMaxMessageImageBytes        = 200 * 1024 * 1024
	DefaultMaxImagePixels              = 64_000_000
	DefaultMaxImageDimension           = 65_535
	DefaultNormalizedImageMaxPixels    = 2048 * 2048
	DefaultNormalizedImageMaxDimension = 8192
	DefaultNormalizedImageMaxBytes     = 4 * 1024 * 1024
	DefaultImageCompressionConcurrency = 2
	MaxImageCompressionConcurrency     = 8
	defaultRequestImageMinShrinkFactor = 1.1
	defaultRequestImageByteHeadroom    = 0.95
)

// Config is the local attachment backend configuration.
type Config struct {
	// DshHome is the explicit harness home; empty follows the env default.
	DshHome                     string  `json:"dshHome"`
	MaxImageBytes               int     `json:"maxImageBytes"`
	MaxImagesPerMessage         int     `json:"maxImagesPerMessage"`
	MaxMessageImageBytes        int     `json:"maxMessageImageBytes"`
	MaxImagePixels              int     `json:"maxImagePixels"`
	MaxImageDimension           int     `json:"maxImageDimension"`
	NormalizedImageMaxPixels    int     `json:"normalizedImageMaxPixels"`
	NormalizedImageMaxDimension int     `json:"normalizedImageMaxDimension"`
	NormalizedImageMaxBytes     int     `json:"normalizedImageMaxBytes"`
	RequestImageMinShrinkFactor float64 `json:"requestImageMinShrinkFactor"`
	RequestImageByteHeadroom    float64 `json:"requestImageByteHeadroom"`
	ImageCompressionConcurrency int     `json:"imageCompressionConcurrency"`
}

func positiveInt(def int) *schemastery.Schema {
	return schemastery.Number().Step(1).Min(1).Default(def)
}

// ConfigSchema is DSH's LocalAttachmentStore.Config.
var ConfigSchema = schemastery.Object(
	schemastery.Field("dshHome", schemastery.String()),
	schemastery.Field("maxImageBytes", positiveInt(DefaultMaxImageBytes)),
	schemastery.Field("maxImagesPerMessage", positiveInt(DefaultMaxImagesPerMessage)),
	schemastery.Field("maxMessageImageBytes", positiveInt(DefaultMaxMessageImageBytes)),
	schemastery.Field("maxImagePixels", positiveInt(DefaultMaxImagePixels)),
	schemastery.Field("maxImageDimension", positiveInt(DefaultMaxImageDimension)),
	schemastery.Field("normalizedImageMaxPixels", positiveInt(DefaultNormalizedImageMaxPixels)),
	schemastery.Field("normalizedImageMaxDimension", positiveInt(DefaultNormalizedImageMaxDimension)),
	schemastery.Field("normalizedImageMaxBytes", positiveInt(DefaultNormalizedImageMaxBytes)),
	schemastery.Field("requestImageMinShrinkFactor", schemastery.Number().Min(1+0x1p-52).Max(math.MaxFloat64).Default(defaultRequestImageMinShrinkFactor)),
	schemastery.Field("requestImageByteHeadroom", schemastery.Number().Min(math.SmallestNonzeroFloat64).Max(1).Default(defaultRequestImageByteHeadroom)),
	schemastery.Field("imageCompressionConcurrency", schemastery.Number().Step(1).Min(1).Max(MaxImageCompressionConcurrency).Default(DefaultImageCompressionConcurrency)),
)

// readImageForRequest is the stored read a shared request transform starts
// with. It is a variable so the sharing tests can count transforms and watch
// the shared cancellation reason, mirroring DSH's
// `vi.spyOn(attachments, 'readImage')`.
var readImageForRequest = func(store *LocalAttachmentStore, ctx context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return store.ReadImage(ctx, ref)
}

type sharedRequest struct {
	ctx     context.Context
	cancel  context.CancelCauseFunc
	done    chan struct{}
	result  attachment.RequestImageAttachment
	err     error
	waiters int
}

// LocalAttachmentStore is the persistent content-addressed local store.
type LocalAttachmentStore struct {
	// Root is the absolute versioned storage root `<home>/attachments/v1`.
	Root                string
	limits              attachment.ImageAttachmentLimits
	NormalizationPolicy NormalizationPolicy
	resizePolicy        RequestImageResizePolicy
	cacheRoot           string
	compression         *CompressionLimiter

	mu       sync.Mutex
	inflight map[string]*sharedRequest
}

var _ attachment.AttachmentStore = (*LocalAttachmentStore)(nil)

func orDefault[T int | float64](v, def T) T {
	if v == 0 {
		return def
	}
	return v
}

// NewLocalAttachmentStore builds the store from config (zero fields take
// the DSH defaults).
func NewLocalAttachmentStore(config Config) (*LocalAttachmentStore, error) {
	home := homepaths.ResolveDshHome(config.DshHome, nil)
	minShrink := orDefault(config.RequestImageMinShrinkFactor, defaultRequestImageMinShrinkFactor)
	headroom := orDefault(config.RequestImageByteHeadroom, defaultRequestImageByteHeadroom)
	if math.IsInf(minShrink, 0) || math.IsNaN(minShrink) || minShrink <= 1 {
		return nil, fmt.Errorf("attachment-local: requestImageMinShrinkFactor must be a finite number greater than one")
	}
	if math.IsNaN(headroom) || headroom <= 0 || headroom > 1 {
		return nil, fmt.Errorf("attachment-local: requestImageByteHeadroom must be a finite number in (0, 1]")
	}
	concurrency := orDefault(config.ImageCompressionConcurrency, DefaultImageCompressionConcurrency)
	if concurrency < 1 || concurrency > MaxImageCompressionConcurrency {
		return nil, fmt.Errorf("attachment-local: imageCompressionConcurrency must be an integer from 1 through %d", MaxImageCompressionConcurrency)
	}
	return &LocalAttachmentStore{
		Root:      filepath.Join(home, "attachments", "v1"),
		cacheRoot: homepaths.DshCachePathIn(home, "attachments"),
		limits: attachment.ImageAttachmentLimits{
			MaxImageBytes:        orDefault(config.MaxImageBytes, DefaultMaxImageBytes),
			MaxImagesPerMessage:  orDefault(config.MaxImagesPerMessage, DefaultMaxImagesPerMessage),
			MaxMessageImageBytes: orDefault(config.MaxMessageImageBytes, DefaultMaxMessageImageBytes),
			MaxImagePixels:       orDefault(config.MaxImagePixels, DefaultMaxImagePixels),
			MaxImageDimension:    orDefault(config.MaxImageDimension, DefaultMaxImageDimension),
			MediaTypes:           []attachment.ImageMediaType{attachment.MediaPNG, attachment.MediaJPEG, attachment.MediaWebP, attachment.MediaGIF},
		},
		NormalizationPolicy: NormalizationPolicy{
			MaxPixels:    orDefault(config.NormalizedImageMaxPixels, DefaultNormalizedImageMaxPixels),
			MaxDimension: orDefault(config.NormalizedImageMaxDimension, DefaultNormalizedImageMaxDimension),
			MaxBytes:     orDefault(config.NormalizedImageMaxBytes, DefaultNormalizedImageMaxBytes),
		},
		resizePolicy: RequestImageResizePolicy{MinShrinkFactor: minShrink, ByteHeadroom: headroom},
		compression:  NewCompressionLimiter(concurrency),
		inflight:     map[string]*sharedRequest{},
	}, nil
}

// ImageCompressionConcurrency is the resolved compression limit.
func (s *LocalAttachmentStore) ImageCompressionConcurrency() int { return s.compression.Concurrency() }

// ImageLimits implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) ImageLimits() attachment.ImageAttachmentLimits { return s.limits }

// ValidateImage implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) ValidateImage(input attachment.SaveImageAttachment) error {
	_, err := Run(s.compression, func() (struct{}, error) {
		return struct{}{}, ValidateImageFile(input, s.limits, s.NormalizationPolicy)
	})
	return err
}

// SaveImages implements attachment.AttachmentStore: prepare all members
// concurrently (bounded), then commit in order.
func (s *LocalAttachmentStore) SaveImages(inputs []attachment.SaveImageAttachment) ([]attachment.ImageAttachmentRef, error) {
	if err := attachment.ValidateImageBatch(s.limits, inputs); err != nil {
		return nil, err
	}
	prepared := make([]PreparedImageFile, len(inputs))
	errs := make([]error, len(inputs))
	var wg sync.WaitGroup
	for i, input := range inputs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			prepared[i], errs[i] = Run(s.compression, func() (PreparedImageFile, error) {
				return PrepareImageFile(input, s.limits, s.NormalizationPolicy)
			})
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	refs := make([]attachment.ImageAttachmentRef, 0, len(prepared))
	for _, image := range prepared {
		ref, err := CommitPreparedImageFile(s.Root, image)
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// SaveImage implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) SaveImage(input attachment.SaveImageAttachment) (attachment.ImageAttachmentRef, error) {
	prepared, err := Run(s.compression, func() (PreparedImageFile, error) {
		return PrepareImageFile(input, s.limits, s.NormalizationPolicy)
	})
	if err != nil {
		return attachment.ImageAttachmentRef{}, err
	}
	return CommitPreparedImageFile(s.Root, prepared)
}

// ReadImage implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) ReadImage(ctx context.Context, ref attachment.ImageAttachmentRef) (attachment.StoredImageAttachment, error) {
	return ReadImageFile(ctx, s.Root, ref)
}

// ImageHostPath implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) ImageHostPath(ref attachment.ImageAttachmentRef) (string, bool, error) {
	path, err := NormalizedImagePath(s.Root, ref)
	return path, err == nil, err
}

// SaveFile implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) SaveFile(input attachment.SaveFileAttachment) (attachment.FileAttachmentRef, error) {
	return SaveFileVerbatim(s.Root, input)
}

// SaveFileStream implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) SaveFileStream(input attachment.SaveFileStreamAttachment) (attachment.FileAttachmentRef, error) {
	return SaveFileStreamVerbatim(s.Root, input)
}

// ReadFileStream implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) ReadFileStream(ctx context.Context, ref attachment.FileAttachmentRef) (io.ReadCloser, error) {
	return ReadFileStreamVerbatim(ctx, s.Root, ref)
}

// FileHostPath implements attachment.AttachmentStore.
func (s *LocalAttachmentStore) FileHostPath(ref attachment.FileAttachmentRef) (string, bool, error) {
	path, err := StoredFilePath(s.Root, ref)
	return path, err == nil, err
}

// ReadImageRequest implements attachment.AttachmentStore. Concurrent callers
// for one variant share one transformation; it is cancelled only when every
// waiter has cancelled.
func (s *LocalAttachmentStore) ReadImageRequest(ctx context.Context, ref attachment.ImageAttachmentRef, target attachment.ImageRequestTarget) (attachment.RequestImageAttachment, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctxErr(ctx); err != nil {
		return attachment.RequestImageAttachment{}, err
	}
	key := string(RequestImageVariantID(ref, target, s.resizePolicy))
	s.mu.Lock()
	op := s.inflight[key]
	if op != nil && op.ctx.Err() != nil {
		delete(s.inflight, key)
		op = nil
	}
	if op == nil {
		shared, cancel := context.WithCancelCause(context.Background())
		op = &sharedRequest{ctx: shared, cancel: cancel, done: make(chan struct{})}
		s.inflight[key] = op
		go func() {
			op.result, op.err = Run(s.compression, func() (attachment.RequestImageAttachment, error) {
				stored, err := readImageForRequest(s, shared, ref)
				if err != nil {
					return attachment.RequestImageAttachment{}, err
				}
				return ReadRequestImageFile(shared, s.cacheRoot, stored, target, s.resizePolicy)
			})
			close(op.done)
			s.mu.Lock()
			if s.inflight[key] == op {
				delete(s.inflight, key)
			}
			s.mu.Unlock()
		}()
	}
	op.waiters++
	s.mu.Unlock()
	select {
	case <-op.done:
		s.release(op, false, nil)
		return op.result, op.err
	case <-ctx.Done():
		s.release(op, true, context.Cause(ctx))
		return attachment.RequestImageAttachment{}, context.Cause(ctx)
	}
}

func (s *LocalAttachmentStore) release(op *sharedRequest, cancelled bool, cause error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op.waiters--
	if cancelled && op.waiters == 0 {
		select {
		case <-op.done:
		default:
			op.cancel(cause)
		}
	}
}

// Plugin provides the `attachments` service.
type Plugin struct{}

// Name implements cordis.Plugin.
func (Plugin) Name() string { return "attachment-local" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (Plugin) ConfigSchema() cordis.ConfigSchema { return ConfigSchema }

// Activate implements cordis.Plugin.
func (Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	config, err := schemastery.Parse[Config](ConfigSchema, value)
	if err != nil {
		return err
	}
	store, err := NewLocalAttachmentStore(config)
	if err != nil {
		return err
	}
	_, err = ctx.Provide(attachment.Key, attachment.AttachmentStore(store))
	return err
}
