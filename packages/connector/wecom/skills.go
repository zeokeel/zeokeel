// Port of DSH packages/connector/wecom/src/skills.ts.
//
// The packaged `wecom` entry skill and the upstream guides it indexes.

package wecom

import (
	"embed"

	upstreamskills "github.com/zeokeel/zeokeel/packages/connector/upstream-skills"
)

// packagedSkills is the package's `skills/` directory; the entry, whose
// index names each guide by its repository path `skills/<guide>/SKILL.md`,
// is `skills/wecom/SKILL.md` (DSH ENTRY; written to disk at load).
//
//go:embed skills
var packagedSkills embed.FS

// WECOM_SKILLS is every skill of the official WeCom CLI repository, at the
// commit the entry's index and guidance were verified with.
var WECOM_SKILLS = upstreamskills.UpstreamSkillSet{
	UpstreamSkillSelection: upstreamskills.UpstreamSkillSelection{
		Repository: "WecomTeam/wecom-cli",
		Commit:     "4c74ff28838d8fba267eaab5179d9d56f9ca61ae",
		Directory:  "skills",
		Exclude:    []string{},
		License:    "LICENSE",
	},
	Bytes:  1_754_686,
	Sha256: "c75045cc5297d5886c8a7ff01c993a782e50cbd4aa6f6559394b695157d52e10",
}
