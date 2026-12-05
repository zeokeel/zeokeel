// Go-only helper for resolver.ts `launchDetachedApp`'s environment.

package openinapp

import (
	"strings"

	"github.com/zeokeel/zeokeel/packages/subprocess/subprocess"
)

func init() {
	scrubbedLaunchEnv = func(extra map[string]string) []string {
		env := map[string]string{}
		for name, value := range subprocess.ScrubbedParentEnv() {
			// Desktop runs the Host with ELECTRON_RUN_AS_NODE=1; inheriting it
			// starts Electron apps such as VS Code in Node mode.
			if strings.ToUpper(name) != "ELECTRON_RUN_AS_NODE" {
				env[name] = value
			}
		}
		for name, value := range extra {
			env[name] = value
		}
		list := make([]string, 0, len(env))
		for name, value := range env {
			list = append(list, name+"="+value)
		}
		return list
	}
}
