// Port of DSH packages/connector/tencent-meeting/src/skills.ts.
//
// The packaged `tencent-meeting` entry skill and the upstream guide it indexes.

package tencentmeeting

import (
	"embed"

	upstreamskills "github.com/zeokeel/zeokeel/packages/connector/upstream-skills"
)

// packagedSkills is the package's `skills/` directory; the entry, which opens
// the guide by its repository path `skills/tmeet-skill/SKILL.md`, is
// `skills/tencent-meeting/SKILL.md` (DSH ENTRY; written to disk at load).
//
//go:embed skills
var packagedSkills embed.FS

// TMEET_SKILLS is the official tmeet guide at the release the plugin
// installs, without `scripts/agent_init.py`, which the entry tells the agent
// to skip because DSH runs `tmeet` by its absolute path.
var TMEET_SKILLS = upstreamskills.UpstreamSkillSet{
	UpstreamSkillSelection: upstreamskills.UpstreamSkillSelection{
		Repository: "TencentCloud/tencentmeeting-cli",
		Commit:     "e631b355da2b001d24b82f453b65d96f39c59865",
		Directory:  "skills/tmeet-skill",
		Exclude:    []string{"skills/tmeet-skill/scripts/agent_init.py"},
		License:    "LICENSE",
	},
	Bytes:  181_429,
	Sha256: "9bbdf81af17a49e1610063acd2a29f274313411e64a91e028588e3feb55bb7db",
}
