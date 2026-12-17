package imbottest

import (
	"errors"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

// frame 是 mock 服务器收到的一帧。
type frame struct {
	data   []byte
	binary bool
}

var codec = websocket.Codec{
	Marshal: func(v any) ([]byte, byte, error) {
		f, ok := v.(frame)
		if !ok {
			return nil, 0, errors.New("imbottest: 不支持的帧")
		}
		if f.binary {
			return f.data, websocket.BinaryFrame, nil
		}
		return f.data, websocket.TextFrame, nil
	},
	Unmarshal: func(data []byte, pt byte, v any) error {
		f := v.(*frame)
		f.data, f.binary = data, pt == websocket.BinaryFrame
		return nil
	},
}

// conn 是服务端的一条连接。
type conn struct {
	ws  *websocket.Conn
	wmu sync.Mutex
}

func (c *conn) send(f frame) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return codec.Send(c.ws, f)
}

// waitFor 每 5 毫秒检查 cond，直到为真或超时；返回最终结果。
func waitFor(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}
