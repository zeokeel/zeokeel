// Port of DSH packages/test-support/agent-loop-testkit/src/working-directory-fixture.ts.
//
// Directory collaborator for consumer-only tests with structural Agent stubs.

package agentlooptestkit

import (
	"os"

	cordis "github.com/zeokeel/zeokeel-kernel"

	"github.com/zeokeel/zeokeel/packages/fs/fs"
	fslocal "github.com/zeokeel/zeokeel/packages/fs/fs-local"
	workingdirectory "github.com/zeokeel/zeokeel/packages/session/working-directory"
)

// ProvideWorkingDirectoryFixture mounts the `workingDirectory` owner with a
// fixed deployment fallback, so consumer-only tests with structural Agent
// stubs read directory values from the Session header (or the fallback)
// without preparing anything themselves.
//
// Deviation from DSH: DSH supplies a plain collaborator object, so its
// `ensure` never touches a filesystem. Go's service key is the concrete
// owner, so this helper mounts the real owner instead of fabricating one:
// `Get` has the same contract, while `Ensure` performs the real validation
// (which needs the `fs`, `sessionProjections`, and `systemPrompt` services in
// scope; a local filesystem is mounted when none is active). defaultDirectory
// "" uses the process working directory, as DSH's process.cwd() default does.
func ProvideWorkingDirectoryFixture(ctx cordis.Context, defaultDirectory string) error {
	if defaultDirectory == "" {
		directory, err := os.Getwd()
		if err != nil {
			return err
		}
		defaultDirectory = directory
	}
	if _, ok := cordis.Get(ctx, fs.Key); !ok {
		if err := mount(ctx, fslocal.Plugin{}, nil); err != nil {
			return err
		}
	}
	return mount(ctx, &workingdirectory.Plugin{}, map[string]any{"defaultDirectory": defaultDirectory})
}
