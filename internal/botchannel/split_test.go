package botchannel

import (
	"math/rand/v2"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSplitText_ShortAndEmpty(t *testing.T) {
	assert.Nil(t, SplitText("", 100))
	assert.Nil(t, SplitText("  \n ", 100))
	assert.Equal(t, []string{"你好"}, SplitText("你好", 100))
}

func TestSplitText_PrefersParagraphs(t *testing.T) {
	p1 := strings.Repeat("甲", 30) // 90 字节
	p2 := strings.Repeat("乙", 30)
	p3 := strings.Repeat("丙", 30)
	parts := SplitText(p1+"\n\n"+p2+"\n\n"+p3, 200)
	require.Len(t, parts, 2)
	assert.Equal(t, p1+"\n\n"+p2, parts[0])
	assert.Equal(t, p3, parts[1])
}

func TestSplitText_LinesThenRunes(t *testing.T) {
	long := strings.Repeat("长", 100) // 300 字节、没有换行
	parts := SplitText(long, 100)
	require.Greater(t, len(parts), 3)
	for _, p := range parts {
		assert.LessOrEqual(t, len(p), 100)
		assert.True(t, utf8.ValidString(p), "不能切断 UTF-8 字符")
	}
	assert.Equal(t, long, strings.Join(parts, ""))

	lines := "第一行内容\n第二行内容\n第三行内容\n第四行内容"
	parts = SplitText(lines, 40)
	for _, p := range parts {
		assert.False(t, strings.HasPrefix(p, "\n") || strings.HasSuffix(p, "\n"))
		assert.LessOrEqual(t, len(p), 40)
	}
	assert.Equal(t, lines, strings.Join(parts, "\n"))
}

func TestSplitText_CodeFenceReopened(t *testing.T) {
	code := "```go\n" + strings.Repeat("fmt.Println(1)\n", 20) + "```"
	text := "示例：\n\n" + code + "\n\n结束"
	parts := SplitText(text, 160)
	require.Greater(t, len(parts), 1)
	for i, p := range parts {
		assert.LessOrEqual(t, len(p), 160, "第 %d 条超长", i)
		assert.Equal(t, 0, strings.Count(p, "```")%2, "第 %d 条的代码块围栏不成对：%q", i, p)
	}
	assert.True(t, strings.HasPrefix(parts[1], "```go\n"), "续写的代码块要带语言重新打开：%q", parts[1])
}

func TestSplitText_RandomNeverExceeds(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	alphabet := []string{"a", "中", "\n", "\n\n", " ", "```\n", "😀", "- 列表\n"}
	for i := 0; i < 200; i++ {
		var sb strings.Builder
		n := r.IntN(400)
		for j := 0; j < n; j++ {
			sb.WriteString(alphabet[r.IntN(len(alphabet))])
		}
		max := 40 + r.IntN(200)
		for _, p := range SplitText(sb.String(), max) {
			require.LessOrEqual(t, len(p), max)
			require.True(t, utf8.ValidString(p))
			require.NotEmpty(t, strings.TrimSpace(p))
		}
	}
}
