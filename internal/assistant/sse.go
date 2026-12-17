package assistant

import (
	"bufio"
	"errors"
	"io"
	"strings"

	"github.com/zeokeel/zeokeel/internal/outbound"
)

// readSSE 逐个事件解析 Server-Sent Events；fn 返回错误时停止。
// 单行上限与出站客户端的流式单行上限一致（outbound.MaxStreamLineBytes，第 16.6 节）；
// 超过时返回 *outbound.ResponseTooLargeError。
func readSSE(r io.Reader, fn func(event, data string) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), outbound.MaxStreamLineBytes+4<<10)
	var event string
	var data []string
	flush := func() error {
		if len(data) == 0 {
			event = ""
			return nil
		}
		err := fn(event, strings.Join(data, "\n"))
		event, data = "", nil
		return err
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if err := flush(); err != nil {
				return err
			}
		case strings.HasPrefix(line, ":"):
		default:
			k, v, _ := strings.Cut(line, ":")
			v = strings.TrimPrefix(v, " ")
			switch k {
			case "event":
				event = v
			case "data":
				data = append(data, v)
			}
		}
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return &outbound.ResponseTooLargeError{Limit: outbound.MaxStreamLineBytes, Stream: true}
		}
		return err
	}
	return flush()
}
