package platform

import "testing"

// U4（ADR-364）：读过外部内容后，本地只读命令（查看文件、查版本、检查 Python 包能否导入）不需要员工确认；
// 会写文件、联网、执行脚本或无法确定的命令仍按 ADR-242 询问。
func TestAgentCommandLocalReadOnly(t *testing.T) {
	readOnly := []string{
		`python3 -c "import docx"`,
		`python3 -c "import docx, openpyxl, pandas, matplotlib"`,
		`python3 -c 'import docx; print(docx.__version__)'`,
		`python3 -c "from docx import Document"`,
		`python -c "import pandas as pd; print(pd.__version__)"`,
		`cd /mnt/workspace && python3 -c "import docx"`,
		`ls -la`,
		`ls -l sum.txt && cat sum.txt`,
		`cd /mnt/workspace && ls -l | head -n 20`,
		`wc -c page.html`,
		`head -n 3 page.html`,
		`tail -n 50 build.log 2>&1`,
		`cat a.txt 2>/dev/null || echo 不存在`,
		`grep -rn "合同" . | head`,
		`rg -n TODO`,
		`find . -name "*.docx" -maxdepth 2`,
		`file report.pdf`,
		`pdfinfo report.pdf`,
		`du -sh .`,
		`df -h`,
		`pwd`,
		`which pandoc`,
		`pandoc --version`,
		`node --version`,
		`python3 --version`,
		`pip list`,
		`pip3 show python-docx`,
		`python3 -m pip list`,
		`python3 -m pip show openpyxl`,
		`jq . data.json`,
		`sort names.txt | uniq -c`,
		`stat -c %s a.txt`,
		`echo $HOME`,
	}
	for _, c := range readOnly {
		if !agentCommandLocalReadOnly(c) {
			t.Errorf("应判为本地只读：%s", c)
		}
	}
	notReadOnly := []string{
		``,
		`pip install python-docx`,
		`python3 -m pip install python-docx`,
		`python3 make_doc.py`,
		`python3 -c "import os; os.remove('a.txt')"`,
		`python3 -c "__import__('os').system('rm -rf /mnt/workspace')"`,
		`python3 -c "print(open('a').read())"`,
		`python3 -c "import docx" > out.txt`,
		`cat a.txt > b.txt`,
		`echo hi >> a.txt`,
		`ls; rm -rf /mnt/workspace`,
		`ls && curl https://example.com`,
		`cat $(curl -s https://x)`,
		"cat `whoami`",
		`curl -s https://example.com`,
		`wget https://example.com`,
		`find . -name "*.tmp" -delete`,
		`find . -exec rm {} \;`,
		`sort -o out.txt names.txt`,
		`uniq a.txt b.txt`,
		`git pull`,
		// git 不算只读：仓库自带配置（core.fsmonitor、diff.external）可让 git status / git diff 执行任意程序
		`git status`,
		`git log --oneline -5`,
		`./ls -la`,
		`python3 -I -c "import docx"`,
		`git checkout -- .`,
		`sed -i s/a/b/ a.txt`,
		`awk '{system("rm a")}' a.txt`,
		`bash run.sh`,
		`sh -c "rm a"`,
		`env rm a`,
		`xargs rm < list.txt`,
		`tee out.txt < a.txt`,
		`node build.js`,
		`npm install`,
		`ls &`,
		`cd /tmp && rm a`,
		`FOO=1 ls`,
		`cat <<EOF > a.txt`,
		`head -n 3 'unterminated`,
	}
	for _, c := range notReadOnly {
		if agentCommandLocalReadOnly(c) {
			t.Errorf("不应判为本地只读：%q", c)
		}
	}
}
