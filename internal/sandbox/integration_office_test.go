package sandbox

import (
	"strings"
	"testing"
)

// TestIntegrationOfficeRealRootfs（ADR-458、459）：以沙箱用户、默认 1 GB 内存在真实基础镜像里
// 用 OfficeCLI 写 docx/xlsx/pptx，office2pdf 导出 PDF（中文不乱码、不残留 LibreOffice 配置目录），
// pdftoppm 出图、tesseract 识别中文，工具技能目录可读。
func TestIntegrationOfficeRealRootfs(t *testing.T) {
	f := newRealRootfsFixture(t, func(c *RuntimeConfig) {
		c.Limits.MemoryMB = DefaultLimits().MemoryMB
		c.Limits.DiskMB = 512
		c.Limits.ScratchMB = 512
	})
	f.sess.Limits = f.m.cfg.Limits
	out := f.sh(t, `set -e; cd /mnt/workspace
officecli create 周报.docx >/dev/null
officecli add 周报.docx /body --type paragraph --prop text=本周完成沙箱交付 >/dev/null
officecli create 数据.xlsx >/dev/null
officecli set 数据.xlsx /Sheet1/A1 --prop value=销售额 >/dev/null
officecli create 汇报.pptx >/dev/null
officecli add 汇报.pptx / --type slide >/dev/null
for f in 周报.docx 数据.xlsx 汇报.pptx; do office2pdf "$f" pdf >/dev/null; done
ls pdf
pdftotext pdf/周报.pdf - | tr -d '\n'; echo
pdftotext pdf/数据.pdf - | tr -d '\n'; echo
pdftoppm -png -r 150 -f 1 -l 1 pdf/周报.pdf page
tesseract page-1.png - -l chi_sim 2>/dev/null | tr -d ' \n'; echo
ls -d ${TMPDIR:-/tmp}/lo-* 2>/dev/null | wc -l | sed 's/^/lo-left=/'
ls ~/.config/libreoffice 2>/dev/null | wc -l | sed 's/^/lo-home=/'
ls /usr/share/zeokeel/skills/officecli/skills | wc -l | sed 's/^/skills=/'
head -c 0 /usr/share/zeokeel/skills/officecli/skills/officecli-docx/SKILL.md && echo skill-readable`)
	t.Logf("沙箱内输出：\n%s", out)
	for _, want := range []string{"周报.pdf", "数据.pdf", "汇报.pdf", "本周完成沙箱交付", "销售额", "lo-left=0", "lo-home=0", "skills=9", "skill-readable"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q", want)
		}
	}
	if strings.Count(out, "本周完成沙箱交付") < 2 { // pdftotext 一次 + tesseract 识别 PDF 第一页图片一次
		t.Errorf("tesseract 没有从 PDF 页面图片识别出中文")
	}
}
