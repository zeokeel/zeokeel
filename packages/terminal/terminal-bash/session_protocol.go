// Go-only: the terminal-protocol work list that mirrors DSH's
// `emulatorWrites`/`responseWrites` chains in src/session.ts.
//
// DSH writes every PTY chunk into an @xterm/headless terminal asynchronously
// and chains each reply the terminal generates onto the provider write ahead
// of caller input. `protocolWorkPending`, `drainTerminalProtocol`,
// `protocolStateChanged` and `inspectForegroundAfterProtocol` give the send
// lifecycle the same ordering: replies reach the shell before caller input
// and before readiness settles, and a foreground inspection is resampled
// when protocol activity raced it.
//
// The responder itself is in terminal_protocol.go; one worker goroutine owns
// it, parses queued chunks in order, and writes the replies it produces.

package terminalbash

import "github.com/zeokeel/zeokeel/packages/subprocess/subprocess"

// queueProtocolData enqueues one decoded output chunk for the responder
// (DSH `queueEmulatorData`). The caller holds s.mu.
func (s *LocalPtySession) queueProtocolData(data string) {
	if data == "" || s.protoClosed {
		return
	}
	s.protoData = append(s.protoData, data)
	s.protoEmulator++
	s.protoEmulatorSeq++
	s.signalProtocolLocked()
}

// closeProtocol drops pending parse work and stops producing replies (DSH
// `closeEmulator`). Replies already queued still reach the provider, as the
// chained writes they represent have already started.
func (s *LocalPtySession) closeProtocol() {
	if s.protoClosed {
		return
	}
	s.protoClosed = true
	s.protoEmulator -= len(s.protoData)
	s.protoEmulator = max(s.protoEmulator, 0)
	s.protoData = nil
	s.signalProtocolLocked()
}

// protocolWorkPending reports queued parse work or unfinished reply writes
// (DSH `protocolWorkPending`).
func (s *LocalPtySession) protocolWorkPending() bool {
	return s.protoEmulator > 0 || s.protoResponses > 0
}

// protocolChanged reports whether protocol work started since the snapshots
// were taken, or is still outstanding (DSH `protocolStateChanged`).
func (s *LocalPtySession) protocolChanged(emulatorSeq, responseSeq uint64) bool {
	return s.protoEmulatorSeq != emulatorSeq || s.protoResponseSeq != responseSeq || s.protocolWorkPending()
}

// signalProtocolLocked wakes every drain waiter; callers hold s.mu.
func (s *LocalPtySession) signalProtocolLocked() {
	if s.protoWake != nil {
		close(s.protoWake)
		s.protoWake = nil
	}
}

// protocolWaitLocked returns a channel closed on the next protocol state
// change; callers hold s.mu.
func (s *LocalPtySession) protocolWaitLocked() <-chan struct{} {
	if s.protoWake == nil {
		s.protoWake = make(chan struct{})
	}
	return s.protoWake
}

// drainTerminalProtocol waits until no parse work or reply write is pending
// and nothing new started meanwhile (DSH `drainTerminalProtocol`).
func (s *LocalPtySession) drainTerminalProtocol() {
	for {
		s.mu.Lock()
		if !s.protocolWorkPending() {
			s.mu.Unlock()
			return
		}
		wake := s.protocolWaitLocked()
		s.mu.Unlock()
		<-wake
	}
}

// drainProtocolIfPending is DSH's `if (protocolWorkPending()) await
// drainTerminalProtocol()`.
func (s *LocalPtySession) drainProtocolIfPending() {
	s.mu.Lock()
	pending := s.protocolWorkPending()
	s.mu.Unlock()
	if pending {
		s.drainTerminalProtocol()
	}
}

// inspectForegroundForSend is DSH's beginSend/pollReadiness inspection: wait
// for protocol replies to reach the shell, inspect, and resample when
// protocol activity raced the inspection.
func (s *LocalPtySession) inspectForegroundForSend() (*subprocess.TerminalForeground, error) {
	s.drainProtocolIfPending()
	for {
		s.mu.Lock()
		emulatorSeq, responseSeq := s.protoEmulatorSeq, s.protoResponseSeq
		s.mu.Unlock()
		foreground, err := s.terminal.InspectForeground()
		if err != nil {
			s.drainProtocolIfPending()
			return nil, err
		}
		s.mu.Lock()
		changed := s.protocolChanged(emulatorSeq, responseSeq)
		s.mu.Unlock()
		if !changed {
			return foreground, nil
		}
		s.drainProtocolIfPending()
	}
}

// runProtocol is the single owner of the responder: it parses queued chunks
// in arrival order and writes each reply before taking the next item, so
// reply order and the drain conditions match the chained promises in DSH.
func (s *LocalPtySession) runProtocol() {
	var replies []string
	for {
		s.mu.Lock()
		if s.protoClosed {
			s.mu.Unlock()
			close(s.protoDone)
			return
		}
		if len(s.protoData) > 0 {
			data := s.protoData[0]
			s.protoData = s.protoData[1:]
			s.mu.Unlock()
			replies = replies[:0]
			s.responder.onReply = func(reply string) { replies = append(replies, reply) }
			s.responder.Write(data)
			yielded := append([]string(nil), replies...)
			s.mu.Lock()
			s.protoEmulator--
			if !s.protoClosed && len(yielded) > 0 {
				s.protoReplies = append(s.protoReplies, yielded...)
				s.protoResponses += len(yielded)
				s.protoResponseSeq++
			}
			s.signalProtocolLocked()
			s.mu.Unlock()
			continue
		}
		if len(s.protoReplies) > 0 {
			reply := s.protoReplies[0]
			s.protoReplies = s.protoReplies[1:]
			s.mu.Unlock()
			err := s.terminal.Write(reply)
			s.mu.Lock()
			s.protoResponses--
			s.signalProtocolLocked()
			if err != nil {
				if !s.protoClosed && !s.closing {
					s.onTransportFailure(err)
				}
				s.mu.Unlock()
				continue
			}
			s.mu.Unlock()
			continue
		}
		wake := s.protocolWaitLocked()
		s.mu.Unlock()
		<-wake
	}
}
