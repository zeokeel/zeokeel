// Port of DSH packages/experimental/read-aloud/src/frames.ts.
//
// Fixed-size frames of whole 16-bit samples cut from a PCM byte stream.

package readaloud

// PCMFrames re-cuts a PCM byte stream whose chunks split anywhere into frames
// that each decode on their own: frames of frameBytes bytes (even, positive),
// then one shorter frame of whole samples; a final odd byte is dropped. next
// pulls the next chunk (done at the end); emit receives each frame.
func PCMFrames(next func() ([]byte, bool, error), frameBytes int, emit func([]byte) error) error {
	var pending []byte
	for {
		chunk, done, err := next()
		if err != nil {
			return err
		}
		if done {
			break
		}
		if len(pending) == 0 {
			pending = chunk
		} else {
			pending = append(append([]byte(nil), pending...), chunk...)
		}
		offset := 0
		for ; len(pending)-offset >= frameBytes; offset += frameBytes {
			if err := emit(pending[offset : offset+frameBytes]); err != nil {
				return err
			}
		}
		pending = pending[offset:]
	}
	if whole := len(pending) - len(pending)%2; whole > 0 {
		return emit(pending[:whole])
	}
	return nil
}
