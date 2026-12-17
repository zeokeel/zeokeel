package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubTerminal 让 promptSecret 把任意输入视为终端，并以 pw 作为不回显读取的结果。
func stubTerminal(t *testing.T, pw string, err error) *int {
	t.Helper()
	oldFD, oldRead := terminalFD, readPassword
	t.Cleanup(func() { terminalFD, readPassword = oldFD, oldRead })
	calls := 0
	terminalFD = func(io.Reader) (int, bool) { return 7, true }
	readPassword = func(fd int) ([]byte, error) {
		calls++
		if fd != 7 {
			return nil, errors.New("文件描述符错误")
		}
		return []byte(pw), err
	}
	return &calls
}

func TestPromptSecretTerminalNoEcho(t *testing.T) {
	calls := stubTerminal(t, "hidden", nil)
	var w bytes.Buffer
	r := bufio.NewReader(strings.NewReader("should-not-read\n"))
	got, err := promptSecret(strings.NewReader(""), r, &w, "密码：")
	require.NoError(t, err)
	assert.Equal(t, "hidden", got, "终端输入经不回显读取")
	assert.Equal(t, 1, *calls)
	assert.Equal(t, "密码：\n", w.String(), "显示提示，读完后换行")
	rest, _ := r.ReadString('\n')
	assert.Equal(t, "should-not-read\n", rest, "终端模式不消耗行缓冲")
}

func TestPromptSecretTerminalError(t *testing.T) {
	stubTerminal(t, "", errors.New("boom"))
	_, err := promptSecret(strings.NewReader(""), bufio.NewReader(strings.NewReader("")), io.Discard, "密码：")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "读取输入")
}

func TestPromptSecretPipeKeepsLineInput(t *testing.T) {
	var w bytes.Buffer
	in := strings.NewReader("piped\n")
	got, err := promptSecret(in, bufio.NewReader(in), &w, "密码：")
	require.NoError(t, err)
	assert.Equal(t, "piped", got, "非终端输入（管道）按行读取，保持原行为")
	assert.Equal(t, "密码：", w.String())
}

func TestAdminDBPasswordUsesSecretPrompt(t *testing.T) {
	stubTerminal(t, "tty-secret", nil)
	pw, err := adminDBPassword("", strings.NewReader(""), bufio.NewReader(strings.NewReader("")), io.Discard, true)
	require.NoError(t, err)
	assert.Equal(t, "tty-secret", pw)
}

func TestNewPasswordUsesSecretPrompt(t *testing.T) {
	stubTerminal(t, "N3w-Passw0rd!", nil)
	pw, err := newPassword(strings.NewReader(""), bufio.NewReader(strings.NewReader("")), &deps{stderr: io.Discard}, "", true)
	require.NoError(t, err)
	assert.Equal(t, "N3w-Passw0rd!", pw, "两次不回显输入一致")
}

func TestNewPasswordPipeMismatch(t *testing.T) {
	in := strings.NewReader("a\nb\n")
	_, err := newPassword(in, bufio.NewReader(in), &deps{stderr: io.Discard}, "", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "不一致")
}

func TestTerminalFDNonFile(t *testing.T) {
	_, ok := terminalFD(strings.NewReader(""))
	assert.False(t, ok, "非文件输入不是终端")
}
