// Port of the two context services app-boot provides before it installs the
// Loader (DSH `mountRootInclude`: `ctx.provide('dshHomePath', dshHomePath)` and
// `ctx.provide('dshPath', dshPath)`, `src/index.ts`).
//
// DSH provides the `@deepseek-ai/dsh-home-paths` module's own functions, so a
// Loader `!!js` expression — evaluated with `with (ctx)` — reaches them as bare
// names: every shipped `root: !!js dshHomePath('sessions')` row resolves through
// `ctx.dshHomePath`. Go evaluates the same expressions with an interpreter
// (`third_party/loader`), which resolves a bare name to a context service of
// type `loader.HostFunc` first and to its injected home hook second, so these
// services keep the expression scope identical to DSH's.
//
// The values are closed over the home the boot resolved (`ZEOKEEL_HOME` /
// `~/.zeokeel`, or the caller's explicit home), i.e. the home every other row of
// the same tree writes under; DSH's functions re-read `$DSH_HOME` at each call,
// which resolves to the same directory because the launching environment is
// fixed for the life of the process.

package appboot

import (
	cordis "github.com/zeokeel/zeokeel-kernel"
	"github.com/zeokeel/zeokeel/packages/util/home-paths"
	"github.com/zeokeel/zeokeel/third_party/loader"
)

// Home-path service keys (DSH `ctx.provide('dshHomePath', …)` /
// `ctx.provide('dshPath', …)`).
const (
	// DshHomePathServiceName is the service key of `dshHomePath(...segments)`.
	DshHomePathServiceName = "dshHomePath"
	// DshPathServiceName is the service key of `dshPath(category, ...segments)`.
	DshPathServiceName = "dshPath"
)

// DshHomePathKey is the typed handle of the `dshHomePath` service.
var DshHomePathKey = cordis.NewServiceKey[loader.HostFunc](DshHomePathServiceName)

// DshPathKey is the typed handle of the `dshPath` service.
var DshPathKey = cordis.NewServiceKey[loader.HostFunc](DshPathServiceName)

// ProvideHomePaths provides the `dshHomePath` and `dshPath` services under
// home. Boot calls it before it starts the Loader, as DSH does before
// `ctx.plugin(Loader)`; both disposers belong to ctx, so disposing the tree
// withdraws them.
func ProvideHomePaths(ctx cordis.Context, home string) error {
	if _, err := ctx.Provide(DshHomePathKey, loader.HostFunc(func(args []any) (any, error) {
		return homepaths.DshHomePathIn(home, loader.PathSegments(args)...), nil
	})); err != nil {
		return err
	}
	if _, err := ctx.Provide(DshPathKey, loader.HostFunc(func(args []any) (any, error) {
		category, rest, err := loader.CategoryPathLocation(args)
		if err != nil {
			return nil, err
		}
		return homepaths.DshPathIn(homepaths.DshPathLocation{Category: homepaths.DshHomeCategory(category), DshHome: home}, rest...), nil
	})); err != nil {
		return err
	}
	return nil
}
