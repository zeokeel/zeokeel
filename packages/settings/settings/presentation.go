// Go-only helper for the DSH consumer idiom
// `ctx.inject(['settings'], (child) => { child.effect(() =>
// child.settings.configure(presentation, ctx.fiber)) })`.

package settings

import cordis "github.com/zeokeel/zeokeel-kernel"

// Bool returns a pointer to value (for Presentation.Auto).
func Bool(value bool) *bool { return &value }

// ConfigurePresentation registers presentation for ctx's plugin instance
// while the `settings` service is present, and withdraws it when either side
// unloads.
func ConfigurePresentation(ctx cordis.Context, presentation Presentation) error {
	owner := ctx.Fiber()
	_, err := ctx.Inject([]string{ServiceName}, func(child cordis.Context) error {
		forms, ok := child.Get(Key)
		if !ok || forms == nil {
			return nil
		}
		dispose, err := forms.Configure(presentation, owner)
		if err != nil {
			return err
		}
		_, err = child.Effect(func() cordis.Effect { return cordis.Effect{cordis.CleanupOf(dispose)} })
		return err
	})
	return err
}
