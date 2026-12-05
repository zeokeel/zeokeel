// Fixture PTC runtime for the prerequisite-mounting tests.
//
// DSH's testkit spec mounts `FixtureRuntime extends PtcRuntime` before
// `mountAgentLoopTestDependencies({ tools: { mode: 'ptc' } })`; the Go
// prerequisite mount has the same requirement, so the fixture lives here next
// to the helper that needs it.

package agentlooptestkit

import (
	cordis "github.com/zeokeel/zeokeel-kernel"

	ptcruntime "github.com/zeokeel/zeokeel/packages/ptc-runtime/ptc-runtime"
)

// FixturePtcRuntime is the DSH spec's `FixtureRuntime`: a language/isolation
// label, resolve-to-defaults, and an empty program result.
type FixturePtcRuntime struct {
	ptcruntime.BasePtcRuntime
}

// Language implements ptcruntime.PtcRuntime.
func (FixturePtcRuntime) Language() string { return "typescript" }

// Isolation implements ptcruntime.PtcRuntime.
func (FixturePtcRuntime) Isolation() string { return "fixture" }

// Resolve implements ptcruntime.PtcRuntime: it fills the DSH fixture's cwd
// and one-second timeout defaults when the request omits them.
func (FixturePtcRuntime) Resolve(request ptcruntime.PtcRunRequest) (ptcruntime.PtcRunSpec, error) {
	spec := ptcruntime.PtcRunSpec{PtcRunRequest: request}
	if spec.Cwd == "" {
		spec.Cwd = "."
	}
	if spec.TimeoutMs == nil && !spec.NoTimeout {
		timeout := 1000.0
		spec.TimeoutMs = &timeout
	}
	return spec, nil
}

// Run implements ptcruntime.PtcRuntime.
func (FixturePtcRuntime) Run(ptcruntime.PtcRunSpec) (ptcruntime.PtcRunResult, error) {
	return ptcruntime.PtcRunResult{Output: []ptcruntime.PtcOutput{}}, nil
}

// fixturePtcRuntimePlugin provides FixturePtcRuntime as `ctx.ptcRuntime`.
type fixturePtcRuntimePlugin struct{ runtime ptcruntime.PtcRuntime }

// Name implements cordis.Plugin.
func (*fixturePtcRuntimePlugin) Name() string { return "fixture-ptc-runtime" }

// Activate implements cordis.Plugin.
func (p *fixturePtcRuntimePlugin) Activate(ctx cordis.Context, _ cordis.Value) error {
	_, err := cordis.Provide(ctx, ptcruntime.Key, p.runtime)
	return err
}

// MountFixturePtcRuntime provides a FixturePtcRuntime as `ctx.ptcRuntime`, the
// prerequisite for mounting tool-registry-ptc through MountDependencies.
func MountFixturePtcRuntime(ctx cordis.Context) error {
	_, err := ctx.Plugin(&fixturePtcRuntimePlugin{runtime: FixturePtcRuntime{}}, nil)
	return err
}
