// Port of DSH packages/subprocess/subprocess-local/src/control-spawn.ts.
//
// Parent-side setup for one explicitly requested inherited control pipe.

package subprocesslocal

import (
	"fmt"
	"strings"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

// controlEnvironment stamps the private marker on a fresh child environment
// after rejecting a caller override.
func controlEnvironment(env map[string]string, control string) (map[string]string, error) {
	for key := range env {
		if strings.ToUpper(key) == subprocess.SubprocessControlEnv {
			return nil, fmt.Errorf("%s is reserved for subprocess control-channel setup", subprocess.SubprocessControlEnv)
		}
	}
	if control == "pipe" {
		env[subprocess.SubprocessControlEnv] = "pipe"
	}
	return env, nil
}
