// Port of DSH packages/spill/spill-local/src/index.ts.
//
// LocalSpillStore: the host-filesystem implementation of the spill storage
// seam. Persists oversized text to a private, session-scoped file (see
// store.go for the traversal-safe naming and exclusive owner-only write) and
// returns a path locator plus local read/grep retrieval guidance. After
// activation it runs one best-effort startup sweep that reclaims spill files
// older than `cleanupPeriodDays`.

package spilllocal

import (
	"context"
	"path/filepath"
	"time"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/spill/spill"
	"github.com/zeokeel/zeokeel/third_party/schemastery"
)

// msPerDay converts cleanupPeriodDays to the sweep cutoff.
const msPerDay = 24 * 60 * 60 * 1000

// RetrievalHint is the model-facing retrieval guidance of a local spill.
const RetrievalHint = "Use read with offset/limit, or grep this path to search within it."

// Config is the DSH `LocalSpillStore.Config` schema.
var Config = schemastery.Object(
	schemastery.Field("root", schemastery.String()),
	schemastery.Field("cleanupPeriodDays", schemastery.Number().Step(1).Min(0).Default(30)),
)

// LocalSpillStoreConfig is the decoded Config.
type LocalSpillStoreConfig struct {
	// Root is the spill root; nil uses the private per-process default.
	Root *string `json:"root"`
	// CleanupPeriodDays is the sweep age in days; 0 disables cleanup.
	CleanupPeriodDays float64 `json:"cleanupPeriodDays"`
}

// LocalSpillStore is the local-filesystem spill backend.
type LocalSpillStore struct {
	// Root is the resolved absolute spill root, fixed at construction.
	Root   string
	Config LocalSpillStoreConfig

	// GatherRoots is the test seam for the roots the startup sweep covers
	// (DSH `protected gatherRoots`); nil uses GatherSweepRoots.
	GatherRoots func(warn WarnFn) []SweepRoot
	// DefaultRootsBase is the test seam for the directory scanned for prior
	// default roots (DSH `protected defaultRootsBase`); "" is the OS temp dir.
	DefaultRootsBase string
}

// NewLocalSpillStore resolves the root of a store.
func NewLocalSpillStore(config LocalSpillStoreConfig) (*LocalSpillStore, error) {
	store := &LocalSpillStore{Config: config}
	if config.Root != nil {
		root, err := filepath.Abs(*config.Root)
		if err != nil {
			return nil, err
		}
		store.Root = root
	} else {
		root, err := PrivateRoot()
		if err != nil {
			return nil, err
		}
		store.Root = root
	}
	return store, nil
}

func (s *LocalSpillStore) gatherRoots(warn WarnFn) []SweepRoot {
	if s.GatherRoots != nil {
		return s.GatherRoots(warn)
	}
	return GatherSweepRoots(s.Root, warn, s.DefaultRootsBase)
}

// RunCleanup runs the one-shot cleanup at the configured age cutoff; it never
// fails.
func (s *LocalSpillStore) RunCleanup(warn WarnFn) {
	cutoffMs := time.Now().UnixMilli() - int64(s.Config.CleanupPeriodDays*msPerDay)
	roots := s.gatherRoots(warn)
	SweepSpillRoots(SweepOptions{Roots: roots, CutoffMs: cutoffMs, Warn: warn})
}

// SaveText implements SpillStore.
func (s *LocalSpillStore) SaveText(_ context.Context, input spill.SaveTextSpill) (spill.SpillRef, error) {
	saved, err := SaveTextFile(SaveTextOptions{
		Root:          s.Root,
		SessionID:     string(input.Owner.SessionID),
		SuggestedName: input.SuggestedName,
		Content:       input.Content,
	})
	if err != nil {
		return spill.SpillRef{}, err
	}
	return spill.SpillRef{Locator: spill.SpillLocator(saved.Path), Bytes: saved.Bytes, RetrievalHint: RetrievalHint}, nil
}

// Plugin mounts LocalSpillStore as `ctx.spillStore`.
type Plugin struct {
	// Prepare adjusts the store before activation finishes (test seam for
	// GatherRoots / DefaultRootsBase).
	Prepare func(*LocalSpillStore)
}

// Name implements cordis.Plugin.
func (*Plugin) Name() string { return "LocalSpillStore" }

// ConfigSchema implements cordis.PluginConfigSchema.
func (*Plugin) ConfigSchema() cordis.ConfigSchema { return Config }

// Activate implements cordis.Plugin: it provides the store, then launches one
// best-effort sweep that does not delay availability; the fiber's disposal
// awaits it.
func (p *Plugin) Activate(ctx cordis.Context, value cordis.Value) error {
	var config LocalSpillStoreConfig
	if err := schemastery.Decode(value, &config); err != nil {
		return err
	}
	store, err := NewLocalSpillStore(config)
	if err != nil {
		return err
	}
	if p.Prepare != nil {
		p.Prepare(store)
	}
	if _, err := ctx.Provide(spill.Key, spill.SpillStore(store)); err != nil {
		return err
	}
	_, err = ctx.EffectLabeled("spill-local cleanup sweep", func() cordis.Effect {
		done := make(chan struct{})
		if store.Config.CleanupPeriodDays > 0 {
			logger := ctx.Logger()
			go func() {
				defer close(done)
				store.RunCleanup(func(message string) { logger.Warn(message, nil) })
			}()
		} else {
			close(done)
		}
		return cordis.Effect{cordis.CleanupOf(func() { <-done })}
	})
	return err
}
