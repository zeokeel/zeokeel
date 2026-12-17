package imbot

import (
	"errors"
	"fmt"
)

// FeishuFrame 是飞书长连接的帧（larksuite/oapi-sdk-go ws/pbbp2.pb.go，proto2）：
//
//	1 SeqID uint64、2 LogID uint64、3 service int32、4 method int32（必填）
//	5 headers repeated Header{1 key, 2 value}、6 payload_encoding、7 payload_type、8 payload bytes、9 LogIDNew
//
// 按 protobuf 线格式手写编解码，不引入 protobuf 依赖（ADR-397）。
type FeishuFrame struct {
	SeqID           uint64
	LogID           uint64
	Service         int32
	Method          int32
	Headers         []FeishuHeader
	PayloadEncoding string
	PayloadType     string
	Payload         []byte
	LogIDNew        string
}

type FeishuHeader struct{ Key, Value string }

const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

var errPBTruncated = errors.New("飞书帧格式错误：数据不完整")

func (f FeishuFrame) Header(key string) string {
	for _, h := range f.Headers {
		if h.Key == key {
			return h.Value
		}
	}
	return ""
}

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func appendTag(b []byte, field int, wire int) []byte {
	return appendVarint(b, uint64(field)<<3|uint64(wire))
}

func appendBytesField(b []byte, field int, v []byte) []byte {
	b = appendTag(b, field, wireBytes)
	b = appendVarint(b, uint64(len(v)))
	return append(b, v...)
}

func (f FeishuFrame) Marshal() []byte {
	var b []byte
	b = appendTag(b, 1, wireVarint)
	b = appendVarint(b, f.SeqID)
	b = appendTag(b, 2, wireVarint)
	b = appendVarint(b, f.LogID)
	b = appendTag(b, 3, wireVarint)
	b = appendVarint(b, uint64(int64(f.Service)))
	b = appendTag(b, 4, wireVarint)
	b = appendVarint(b, uint64(int64(f.Method)))
	for _, h := range f.Headers {
		var hb []byte
		hb = appendBytesField(hb, 1, []byte(h.Key))
		hb = appendBytesField(hb, 2, []byte(h.Value))
		b = appendBytesField(b, 5, hb)
	}
	if f.PayloadEncoding != "" {
		b = appendBytesField(b, 6, []byte(f.PayloadEncoding))
	}
	if f.PayloadType != "" {
		b = appendBytesField(b, 7, []byte(f.PayloadType))
	}
	if f.Payload != nil {
		b = appendBytesField(b, 8, f.Payload)
	}
	if f.LogIDNew != "" {
		b = appendBytesField(b, 9, []byte(f.LogIDNew))
	}
	return b
}

// pbReader 顺序读取 protobuf 字段。
type pbReader struct {
	b []byte
	i int
}

func (r *pbReader) varint() (uint64, error) {
	var v uint64
	for shift := uint(0); shift < 64; shift += 7 {
		if r.i >= len(r.b) {
			return 0, errPBTruncated
		}
		c := r.b[r.i]
		r.i++
		v |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return v, nil
		}
	}
	return 0, errors.New("飞书帧格式错误：varint 过长")
}

func (r *pbReader) bytes() ([]byte, error) {
	n, err := r.varint()
	if err != nil {
		return nil, err
	}
	if n > uint64(len(r.b)-r.i) {
		return nil, errPBTruncated
	}
	v := r.b[r.i : r.i+int(n)]
	r.i += int(n)
	return v, nil
}

func (r *pbReader) skip(wire int) error {
	switch wire {
	case wireVarint:
		_, err := r.varint()
		return err
	case wireBytes:
		_, err := r.bytes()
		return err
	case wireFixed32:
		if len(r.b)-r.i < 4 {
			return errPBTruncated
		}
		r.i += 4
	case wireFixed64:
		if len(r.b)-r.i < 8 {
			return errPBTruncated
		}
		r.i += 8
	default:
		return fmt.Errorf("飞书帧格式错误：不支持的线类型 %d", wire)
	}
	return nil
}

// fields 逐个读取字段，交给 fn 处理；fn 返回 false 表示不认识该字段（跳过）。
func (r *pbReader) fields(fn func(field, wire int) (bool, error)) error {
	for r.i < len(r.b) {
		tag, err := r.varint()
		if err != nil {
			return err
		}
		field, wire := int(tag>>3), int(tag&7)
		ok, err := fn(field, wire)
		if err != nil {
			return err
		}
		if !ok {
			if err := r.skip(wire); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *FeishuFrame) Unmarshal(b []byte) error {
	*f = FeishuFrame{}
	r := &pbReader{b: b}
	return r.fields(func(field, wire int) (bool, error) {
		switch {
		case field >= 1 && field <= 4 && wire == wireVarint:
			v, err := r.varint()
			if err != nil {
				return true, err
			}
			switch field {
			case 1:
				f.SeqID = v
			case 2:
				f.LogID = v
			case 3:
				f.Service = int32(v)
			case 4:
				f.Method = int32(v)
			}
			return true, nil
		case field >= 5 && field <= 9 && wire == wireBytes:
			v, err := r.bytes()
			if err != nil {
				return true, err
			}
			switch field {
			case 5:
				h, err := unmarshalHeader(v)
				if err != nil {
					return true, err
				}
				f.Headers = append(f.Headers, h)
			case 6:
				f.PayloadEncoding = string(v)
			case 7:
				f.PayloadType = string(v)
			case 8:
				f.Payload = append([]byte{}, v...)
			case 9:
				f.LogIDNew = string(v)
			}
			return true, nil
		}
		return false, nil
	})
}

func unmarshalHeader(b []byte) (FeishuHeader, error) {
	var h FeishuHeader
	r := &pbReader{b: b}
	err := r.fields(func(field, wire int) (bool, error) {
		if (field == 1 || field == 2) && wire == wireBytes {
			v, err := r.bytes()
			if err != nil {
				return true, err
			}
			if field == 1 {
				h.Key = string(v)
			} else {
				h.Value = string(v)
			}
			return true, nil
		}
		return false, nil
	})
	return h, err
}
