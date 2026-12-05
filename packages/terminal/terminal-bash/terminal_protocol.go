// Go-only: the minimal terminal-query responder that stands in for DSH's
// `@xterm/headless` emulator in src/session.ts.
//
// DSH feeds every PTY chunk into a headless xterm terminal and writes the
// replies that terminal generates (DSR cursor-position/status reports, DA1,
// DA2, DECRQM) back to the PTY. Those replies are observable by the shell,
// and the send lifecycle drains them before caller input and before
// readiness settles. Go has no emulator dependency (PORTING.md §3), so this
// file keeps just enough screen state to answer the queries exactly as
// xterm-headless 6.0.0 does: two buffers (normal/alternate) with cursor and
// saved cursor, the scroll region, tab stops, and the DEC private/ANSI modes
// DECRQM reports. Everything a program can print that cannot move the cursor
// (attributes, erase, scroll content, insert/delete) is consumed and ignored.
//
// The replies follow xterm-headless 6.0.0 (`deviceStatus`,
// `deviceStatusPrivate`, `sendDeviceAttributesPrimary/Secondary`,
// `requestMode`); the golden in testdata/ is generated from the published npm
// package by tools/dshgolden/terminal-queries.mjs.

package terminalbash

import (
	"strconv"
	"unicode"
)

// Parser states of xterm's escape-sequence machine (only the states that
// change how bytes are consumed are distinguished).
const (
	vtGround = iota
	vtEscape
	vtEscapeIntermediate
	vtCSI
	vtCSIIgnore
	vtString // OSC, DCS, APC, PM, SOS: consumed through BEL/ST
	vtStringEscape
)

// DECRQM report values (xterm `ModeReport`).
const (
	modeNotRecognized    = 0
	modeSet              = 1
	modeReset            = 2
	modePermanentlySet   = 3
	modePermanentlyReset = 4
)

// vtBufferState is one xterm buffer (normal or alternate): its cursor, its
// saved cursor (DECSC/DECRC), tab stops and scroll region.
type vtBufferState struct {
	x, y      int
	savedX    int
	savedY    int
	tabs      []bool
	scrollTop int
	scrollBot int
}

func newVTBufferState(cols, rows int) *vtBufferState {
	b := &vtBufferState{scrollBot: rows - 1}
	b.setupTabStops(cols)
	return b
}

// setupTabStops is xterm `Buffer.setupTabStops`: a stop every tabStopWidth
// (8) columns, starting at column 0.
func (b *vtBufferState) setupTabStops(cols int) {
	b.tabs = make([]bool, cols)
	for i := 0; i < cols; i += 8 {
		b.tabs[i] = true
	}
}

// nextStop is xterm `Buffer.nextStop`.
func (b *vtBufferState) nextStop(from, cols int) int {
	t := from
	for {
		t++
		if t >= 0 && t < cols && b.tabs[t] {
			break
		}
		if t >= cols {
			break
		}
	}
	if t >= cols {
		return cols - 1
	}
	if t < 0 {
		return 0
	}
	return t
}

// prevStop is xterm `Buffer.prevStop`.
func (b *vtBufferState) prevStop(from int) int {
	t := from
	for {
		t--
		if t <= 0 || (t < len(b.tabs) && b.tabs[t]) {
			break
		}
	}
	if t < 0 {
		return 0
	}
	return t
}

// terminalQueryResponder answers terminal queries from a decoded text
// stream. It is not safe for concurrent use: one goroutine feeds it.
type terminalQueryResponder struct {
	cols, rows int

	normal, alt *vtBufferState
	active      *vtBufferState

	// DEC private modes reported by DECRQM (xterm `decPrivateModes` and the
	// mouse/encoding services).
	applicationCursorKeys bool
	origin                bool
	wraparound            bool
	cursorBlink           bool
	cursorHidden          bool
	reverseWraparound     bool
	applicationKeypad     bool
	sendFocus             bool
	bracketedPaste        bool
	synchronizedOutput    bool
	mouseProtocol         string // "NONE", "X10", "VT200", "DRAG", "ANY"
	mouseEncoding         string // "DEFAULT", "SGR", "SGR_PIXELS"

	// ANSI modes reported by DECRQM.
	insertMode bool
	convertEol bool

	state        int
	intermediate byte
	prefix       byte
	params       []int
	paramSeen    bool

	onReply func(string)
}

// newTerminalQueryResponder returns a responder for a cols x rows terminal.
// onReply receives each reply exactly as xterm's `onData` would emit it.
func newTerminalQueryResponder(cols, rows int, onReply func(string)) *terminalQueryResponder {
	if cols < 2 {
		cols = 2 // xterm `BufferService` floors
	}
	if rows < 1 {
		rows = 1
	}
	r := &terminalQueryResponder{
		cols:          cols,
		rows:          rows,
		wraparound:    true, // xterm default option
		mouseProtocol: "NONE",
		mouseEncoding: "DEFAULT",
		onReply:       onReply,
	}
	r.resetBuffers()
	return r
}

func (r *terminalQueryResponder) resetBuffers() {
	r.normal = newVTBufferState(r.cols, r.rows)
	r.alt = newVTBufferState(r.cols, r.rows)
	r.active = r.normal
}

// Write consumes one decoded chunk and emits the replies it asks for, in the
// order xterm would.
func (r *terminalQueryResponder) Write(data string) {
	for _, ch := range data {
		r.feed(ch)
	}
}

func (r *terminalQueryResponder) reply(text string) {
	if r.onReply != nil && text != "" {
		r.onReply(text)
	}
}

func (r *terminalQueryResponder) resetSequenceState() {
	r.intermediate = 0
	r.prefix = 0
	r.params = r.params[:0]
	r.paramSeen = false
}

func (r *terminalQueryResponder) feed(ch rune) {
	switch r.state {
	case vtGround:
		r.ground(ch)
	case vtEscape:
		r.escape(ch)
	case vtEscapeIntermediate:
		r.state = vtGround // ESC <intermediate> <final>: charset designation
	case vtCSI:
		r.csi(ch)
	case vtCSIIgnore:
		if ch >= 0x40 && ch <= 0x7e {
			r.state = vtGround
		}
	case vtString:
		switch ch {
		case 0x07: // BEL ends an OSC
			r.state = vtGround
		case 0x1b:
			r.state = vtStringEscape
		}
	case vtStringEscape:
		// ESC inside a string is ST when followed by '\'.
		r.state = vtGround
	}
}

func (r *terminalQueryResponder) ground(ch rune) {
	switch {
	case ch == 0x1b:
		r.state = vtEscape
		r.resetSequenceState()
	case ch == 0x9b: // CSI in C1 form
		r.state = vtCSI
		r.resetSequenceState()
	case ch == 0x9d || ch == 0x90 || ch == 0x9f || ch == 0x98 || ch == 0x9e:
		r.state = vtString
	case ch >= 0x20 && ch <= 0x7e:
		r.print(ch, 1)
	case ch > 0x7e:
		r.print(ch, runeWidth(ch))
	default:
		r.execute(ch)
	}
}

func (r *terminalQueryResponder) execute(ch rune) {
	switch ch {
	case 0x08: // BS
		r.restrict(r.cols - 1)
		if r.active.x > 0 {
			r.active.x--
		}
	case 0x09: // HT
		if r.active.x < r.cols {
			r.active.x = r.active.nextStop(r.active.x, r.cols)
		}
	case 0x0a, 0x0b, 0x0c: // LF, VT, FF
		r.lineFeed()
	case 0x0d: // CR
		r.active.x = 0
	}
	// BEL, SO, SI, NUL and the rest change nothing observable here.
}

func (r *terminalQueryResponder) escape(ch rune) {
	switch ch {
	case '[':
		r.state = vtCSI
		return
	case ']', 'P', 'X', '^', '_':
		r.state = vtString
		return
	case '7':
		r.saveCursor()
	case '8':
		r.restoreCursor()
	case 'D':
		r.index()
	case 'E':
		r.nextLine()
	case 'M':
		r.reverseIndex()
	case 'H':
		if x := r.active.x; x >= 0 && x < len(r.active.tabs) {
			r.active.tabs[x] = true
		}
	case 'c':
		r.fullReset()
	case '%', '(', ')', '*', '+', '-', '.', '/', '#':
		r.state = vtEscapeIntermediate
		return
	}
	r.state = vtGround
}

func (r *terminalQueryResponder) csi(ch rune) {
	switch {
	case ch >= '0' && ch <= '9':
		value := int(ch - '0')
		if r.paramSeen {
			last := &r.params[len(r.params)-1]
			if *last < 0x7fffffff {
				*last = min(0x7fffffff, *last*10+value)
			}
			return
		}
		r.params = append(r.params, value)
		r.paramSeen = true
	case ch == ';':
		if !r.paramSeen {
			r.params = append(r.params, 0) // empty parameter reads as 0
		}
		r.paramSeen = false
	case ch == ':':
		r.paramSeen = false // sub-parameters are not used by these queries
	case ch == '?' || ch == '>' || ch == '<' || ch == '=':
		if len(r.params) == 0 && !r.paramSeen {
			r.prefix = byte(ch)
			return
		}
		r.state = vtCSIIgnore
	case ch >= 0x20 && ch <= 0x2f:
		r.intermediate = byte(ch)
	case ch >= 0x40 && ch <= 0x7e:
		r.dispatch(ch)
		r.state = vtGround
	default:
		r.state = vtCSIIgnore
	}
}

// param is xterm's `(params[i] || def)`.
func (r *terminalQueryResponder) param(i, def int) int {
	if i < len(r.params) && r.params[i] > 0 {
		return r.params[i]
	}
	return def
}

// rawParam is the i-th parameter without the default (absent reads as 0).
func (r *terminalQueryResponder) rawParam(i int) int {
	if i < len(r.params) {
		return r.params[i]
	}
	return 0
}

func (r *terminalQueryResponder) dispatch(final rune) {
	switch {
	case r.intermediate == '$' && final == 'p':
		r.requestMode()
		return
	case r.intermediate == '!' && final == 'p':
		r.softReset()
		return
	case r.intermediate != 0:
		return
	}
	switch final {
	case 'A':
		r.cursorUp(r.param(0, 1))
	case 'B':
		r.cursorDown(r.param(0, 1))
	case 'C':
		r.moveCursor(r.param(0, 1), 0)
	case 'D':
		r.moveCursor(-r.param(0, 1), 0)
	case 'E':
		r.cursorDown(r.param(0, 1))
		r.active.x = 0
	case 'F':
		r.cursorUp(r.param(0, 1))
		r.active.x = 0
	case 'G', '`':
		r.setCursor(r.param(0, 1)-1, r.active.y)
	case 'H', 'f':
		row := r.param(0, 1) - 1
		col := 0
		if len(r.params) >= 2 {
			col = r.param(1, 1) - 1
		}
		r.setCursor(col, row)
	case 'I':
		if r.active.x < r.cols {
			for n := r.param(0, 1); n > 0; n-- {
				r.active.x = r.active.nextStop(r.active.x, r.cols)
			}
		}
	case 'Z':
		if r.active.x < r.cols {
			for n := r.param(0, 1); n > 0; n-- {
				r.active.x = r.active.prevStop(r.active.x)
			}
		}
	case 'J':
		r.restrict(r.cols)
	case 'K':
		r.restrict(r.cols)
	case 'S', 'T':
		// Scrolling content keeps the cursor where it is (no restriction).
	case '@', 'P', 'X':
		r.restrict(r.cols - 1)
	case 'L', 'M':
		// Insert/delete lines restrict the cursor and then move it to the
		// left margin when the cursor is inside the scroll region.
		r.restrict(r.cols - 1)
		if r.active.y >= r.active.scrollTop && r.active.y <= r.active.scrollBot {
			r.active.x = 0
		}
	case 'd':
		r.setCursor(r.active.x, r.param(0, 1)-1)
	case 'e':
		r.moveCursor(0, r.param(0, 1))
	case 'a':
		r.moveCursor(r.param(0, 1), 0)
	case 'b':
		// REP repeats the last *joined* character, which plain text never sets.
	case 'c':
		if r.prefix == '>' {
			if r.rawParam(0) == 0 {
				r.reply("\x1b[>0;276;0c")
			}
		} else if r.rawParam(0) == 0 {
			r.reply("\x1b[?1;2c")
		}
	case 'g':
		switch r.rawParam(0) {
		case 0:
			if x := r.active.x; x >= 0 && x < len(r.active.tabs) {
				r.active.tabs[x] = false
			}
		case 3:
			r.active.tabs = make([]bool, r.cols)
		}
	case 'h':
		r.setModes(true)
	case 'l':
		r.setModes(false)
	case 'm':
		// SGR changes attributes only.
	case 'n':
		r.deviceStatus()
	case 'r':
		r.setScrollRegion()
	case 's':
		r.saveCursor()
	case 't':
		// Window manipulation: xterm-headless answers only when the
		// windowOptions option is enabled, which DSH leaves off.
	case 'u':
		r.restoreCursor()
	}
}

func (r *terminalQueryResponder) deviceStatus() {
	row, col := r.active.y+1, r.active.x+1
	switch r.rawParam(0) {
	case 5:
		r.reply("\x1b[0n")
	case 6:
		if r.prefix == '?' {
			r.reply("\x1b[?" + strconv.Itoa(row) + ";" + strconv.Itoa(col) + "R")
			return
		}
		r.reply("\x1b[" + strconv.Itoa(row) + ";" + strconv.Itoa(col) + "R")
	}
}

// requestMode is xterm `requestMode(params, ansi)`; `?`-prefixed queries
// report DEC private modes, plain ones report the ANSI mode set.
func (r *terminalQueryResponder) requestMode() {
	mode := r.rawParam(0)
	set := modeReset
	if r.prefix != '?' {
		switch mode {
		case 2:
			set = modePermanentlyReset // DECANM: always ANSI
		case 4:
			if r.insertMode {
				set = modeSet
			}
		case 12:
			set = modePermanentlySet // SRM is handled by the shell
		default:
			set = modeNotRecognized
		}
		r.reply("\x1b[" + strconv.Itoa(mode) + ";" + strconv.Itoa(set) + "$y")
		return
	}
	switch mode {
	case 1:
		set = boolMode(r.applicationCursorKeys)
	case 3:
		set = modeNotRecognized // DECCOLM: windowOptions.setWinLines is off
	case 6:
		set = boolMode(r.origin)
	case 7:
		set = boolMode(r.wraparound)
	case 8:
		set = modePermanentlySet
	case 9:
		set = boolMode(r.mouseProtocol == "X10")
	case 12:
		set = boolMode(r.cursorBlink)
	case 25:
		set = boolMode(!r.cursorHidden)
	case 45:
		set = boolMode(r.reverseWraparound)
	case 66:
		set = boolMode(r.applicationKeypad)
	case 67:
		set = modePermanentlyReset
	case 1000:
		set = boolMode(r.mouseProtocol == "VT200")
	case 1002:
		set = boolMode(r.mouseProtocol == "DRAG")
	case 1003:
		set = boolMode(r.mouseProtocol == "ANY")
	case 1004:
		set = boolMode(r.sendFocus)
	case 1005, 1015:
		set = modePermanentlyReset // legacy encodings xterm does not support
	case 1006:
		set = boolMode(r.mouseEncoding == "SGR")
	case 1016:
		set = boolMode(r.mouseEncoding == "SGR_PIXELS")
	case 1048:
		set = modeSet
	case 47, 1047, 1049:
		set = boolMode(r.active != r.normal)
	case 2004:
		set = boolMode(r.bracketedPaste)
	case 2026:
		set = boolMode(r.synchronizedOutput)
	default:
		set = modeNotRecognized
	}
	r.reply("\x1b[?" + strconv.Itoa(mode) + ";" + strconv.Itoa(set) + "$y")
}

func boolMode(value bool) int {
	if value {
		return modeSet
	}
	return modeReset
}

func (r *terminalQueryResponder) setModes(on bool) {
	if r.prefix != '?' {
		for _, mode := range r.params {
			switch mode {
			case 4:
				r.insertMode = on
			case 20:
				r.convertEol = on
			}
		}
		return
	}
	for _, mode := range r.params {
		switch mode {
		case 1:
			r.applicationCursorKeys = on
		case 6:
			r.origin = on
			r.setCursor(0, 0)
		case 7:
			r.wraparound = on
		case 12:
			r.cursorBlink = on
		case 45:
			r.reverseWraparound = on
		case 66:
			r.applicationKeypad = on
		case 9, 1000, 1002, 1003:
			switch {
			case !on:
				r.mouseProtocol = "NONE"
			case mode == 9:
				r.mouseProtocol = "X10"
			case mode == 1000:
				r.mouseProtocol = "VT200"
			case mode == 1002:
				r.mouseProtocol = "DRAG"
			default:
				r.mouseProtocol = "ANY"
			}
		case 1004:
			r.sendFocus = on
		case 1006:
			r.mouseEncoding = "DEFAULT"
			if on {
				r.mouseEncoding = "SGR"
			}
		case 1016:
			r.mouseEncoding = "DEFAULT"
			if on {
				r.mouseEncoding = "SGR_PIXELS"
			}
		case 25:
			r.cursorHidden = !on
		case 1048:
			if on {
				r.saveCursor()
			} else {
				r.restoreCursor()
			}
		case 1049:
			if on {
				r.saveCursor()
			}
			r.setAlternate(on)
			if !on {
				r.restoreCursor()
			}
		case 47, 1047:
			r.setAlternate(on)
		case 2004:
			r.bracketedPaste = on
		case 2026:
			r.synchronizedOutput = on
		}
	}
}

// setAlternate is xterm `Buffers.activateAltBuffer`/`activateNormalBuffer`:
// each direction copies the cursor position from the buffer being left.
func (r *terminalQueryResponder) setAlternate(on bool) {
	if on {
		if r.active == r.alt {
			return
		}
		r.alt.x, r.alt.y = r.normal.x, r.normal.y
		r.active = r.alt
		return
	}
	if r.active == r.normal {
		return
	}
	r.normal.x, r.normal.y = r.alt.x, r.alt.y
	r.alt.x, r.alt.y = 0, 0
	r.active = r.normal
}

func (r *terminalQueryResponder) saveCursor() {
	r.active.savedX, r.active.savedY = r.active.x, r.active.y
}

func (r *terminalQueryResponder) restoreCursor() {
	r.active.x, r.active.y = r.active.savedX, r.active.savedY
	r.restrict(r.cols - 1)
}

func (r *terminalQueryResponder) fullReset() {
	r.resetBuffers()
	r.applicationCursorKeys = false
	r.origin = false
	r.wraparound = true
	r.cursorBlink = false
	r.cursorHidden = false
	r.reverseWraparound = false
	r.applicationKeypad = false
	r.sendFocus = false
	r.bracketedPaste = false
	r.synchronizedOutput = false
	r.mouseProtocol = "NONE"
	r.mouseEncoding = "DEFAULT"
	r.insertMode = false
	r.convertEol = false
}

func (r *terminalQueryResponder) softReset() {
	r.cursorHidden = false
	r.active.scrollTop, r.active.scrollBot = 0, r.rows-1
	r.active.savedX, r.active.savedY = 0, 0
	r.origin = false
	r.insertMode = false
}

// restrict is xterm `_restrictCursor`: x within the buffer, y within the
// scroll region under origin mode and within the buffer otherwise.
func (r *terminalQueryResponder) restrict(maxX int) {
	b := r.active
	b.x = min(maxX, max(0, b.x))
	if r.origin {
		b.y = min(b.scrollBot, max(b.scrollTop, b.y))
		return
	}
	b.y = min(r.rows-1, max(0, b.y))
}

// setCursor is xterm `_setCursor`: the position is relative to the scroll
// region under origin mode, then restricted.
func (r *terminalQueryResponder) setCursor(x, y int) {
	if r.origin {
		r.active.x, r.active.y = x, r.active.scrollTop+y
	} else {
		r.active.x, r.active.y = x, y
	}
	r.restrict(r.cols - 1)
}

// moveCursor is xterm `_moveCursor`.
func (r *terminalQueryResponder) moveCursor(dx, dy int) {
	r.restrict(r.cols - 1)
	r.setCursor(r.active.x+dx, r.active.y+dy)
}

// cursorUp is xterm `cursorUp`: bounded by the distance to the scroll-region
// top when the cursor is at or below it.
func (r *terminalQueryResponder) cursorUp(n int) {
	if r.active.y >= r.active.scrollTop {
		n = min(n, r.active.y-r.active.scrollTop)
	}
	r.moveCursor(0, -n)
}

// cursorDown is xterm `cursorDown`: bounded by the distance to the
// scroll-region bottom when the cursor is at or above it.
func (r *terminalQueryResponder) cursorDown(n int) {
	if r.active.y <= r.active.scrollBot {
		n = min(n, r.active.scrollBot-r.active.y)
	}
	r.moveCursor(0, n)
}

func (r *terminalQueryResponder) setScrollRegion() {
	top := r.param(0, 1) - 1
	bottom := r.rows - 1
	if len(r.params) >= 2 {
		if value := r.params[1]; value > 0 && value <= r.rows {
			bottom = value - 1
		}
	}
	if bottom > top {
		r.active.scrollTop, r.active.scrollBot = top, bottom
		r.setCursor(0, 0)
	}
}

// lineFeed is xterm `lineFeed`: down one row, scrolling at the region bottom
// and staying in the last row otherwise; a pending wrap is cleared.
func (r *terminalQueryResponder) lineFeed() {
	b := r.active
	if r.convertEol {
		b.x = 0
	}
	b.y++
	switch {
	case b.y == b.scrollBot+1:
		b.y--
	case b.y >= r.rows:
		b.y = r.rows - 1
	}
	if b.x >= r.cols {
		b.x--
	}
}

// index is xterm `index`: like a line feed without the carriage return.
func (r *terminalQueryResponder) index() {
	b := r.active
	r.restrict(r.cols - 1)
	b.y++
	switch {
	case b.y == b.scrollBot+1:
		b.y--
	case b.y >= r.rows:
		b.y = r.rows - 1
	}
	r.restrict(r.cols - 1)
}

func (r *terminalQueryResponder) nextLine() {
	r.active.x = 0
	r.index()
}

// reverseIndex is xterm `reverseIndex`: up one row, scrolling the region's
// content down at its top.
func (r *terminalQueryResponder) reverseIndex() {
	r.restrict(r.cols - 1)
	if r.active.y != r.active.scrollTop {
		r.active.y--
	}
	r.restrict(r.cols - 1)
}

// print writes one character of the given display width (xterm `print`).
func (r *terminalQueryResponder) print(ch rune, width int) {
	if width == 0 {
		return // a combining mark joins the previous cell
	}
	b := r.active
	if b.x+width > r.cols {
		if r.wraparound {
			b.x = 0
			b.y++
			switch {
			case b.y == b.scrollBot+1:
				b.y--
			case b.y >= r.rows:
				b.y = r.rows - 1
			}
		} else {
			b.x = r.cols - 1
			if width == 2 {
				return
			}
		}
	}
	b.x += width
}

// runeWidth is the number of display cells xterm gives one rune: 0 for
// combining marks and zero-width joiners, 2 for East Asian Wide/Fullwidth
// and emoji, else 1.
func runeWidth(ch rune) int {
	if ch == 0 || ch == 0x200b || ch == 0x200c || ch == 0x200d ||
		unicode.Is(unicode.Mn, ch) || unicode.Is(unicode.Me, ch) {
		return 0
	}
	if wideRune(ch) {
		return 2
	}
	return 1
}

// wideRune reports the ranges xterm's default Unicode table renders in two
// cells.
func wideRune(ch rune) bool {
	switch {
	case ch >= 0x1100 && ch <= 0x115f,
		ch >= 0x2e80 && ch <= 0x303e,
		ch >= 0x3041 && ch <= 0x33ff,
		ch >= 0x3400 && ch <= 0x4dbf,
		ch >= 0x4e00 && ch <= 0x9fff,
		ch >= 0xa000 && ch <= 0xa4cf,
		ch >= 0xa960 && ch <= 0xa97f,
		ch >= 0xac00 && ch <= 0xd7a3,
		ch >= 0xf900 && ch <= 0xfaff,
		ch >= 0xfe10 && ch <= 0xfe19,
		ch >= 0xfe30 && ch <= 0xfe6f,
		ch >= 0xff00 && ch <= 0xff60,
		ch >= 0xffe0 && ch <= 0xffe6,
		ch >= 0x1f004 && ch <= 0x1f004,
		ch >= 0x1f0cf && ch <= 0x1f0cf,
		ch >= 0x1f18e && ch <= 0x1f18e,
		ch >= 0x1f191 && ch <= 0x1f19a,
		ch >= 0x1f200 && ch <= 0x1f251,
		ch >= 0x1f300 && ch <= 0x1f64f,
		ch >= 0x1f680 && ch <= 0x1f6ff,
		ch >= 0x1f7e0 && ch <= 0x1f7eb,
		ch >= 0x1f900 && ch <= 0x1f9ff,
		ch >= 0x1fa70 && ch <= 0x1faff,
		ch >= 0x20000 && ch <= 0x3fffd:
		return true
	}
	return false
}
