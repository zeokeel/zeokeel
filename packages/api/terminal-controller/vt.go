// Go-only: a minimal VT emulator standing in for DSH's @xterm/headless
// Terminal (no VT emulator dependency is allowed in go.mod). It models only
// what src/screen.ts reads from an xterm buffer: printable cells with East
// Asian wide characters and combining marks, auto-wrap with `isWrapped`
// rows, carriage return / line feed / tab / backspace, cursor movement,
// erase and insert/delete operations, scroll regions, the alternate screen
// (?47/?1047/?1049), bounded scrollback and markers that follow scrollback
// trimming. Colors and other attributes are parsed and dropped; OSC, DCS,
// APC, PM and SOS strings are consumed. Resizing does not reflow rows (see
// PARITY.md).

package terminalcontroller

import (
	"unicode"

	"golang.org/x/text/width"
)

// vtCell is one buffer cell: text "" is an empty (null) cell; width 0 is the
// trailing half of a wide character.
type vtCell struct {
	text  string
	width int
}

type vtLine struct {
	cells   []vtCell
	wrapped bool
}

func newVTLine(cols int) *vtLine {
	line := &vtLine{cells: make([]vtCell, cols)}
	for i := range line.cells {
		line.cells[i].width = 1
	}
	return line
}

func (l *vtLine) ensure(cols int) {
	for len(l.cells) < cols {
		l.cells = append(l.cells, vtCell{width: 1})
	}
}

// translate is xterm `translateToString(trimRight)`: trailing null cells are
// dropped when trimRight is set; wide-character halves contribute nothing.
func (l *vtLine) translate(trimRight bool) string {
	end := len(l.cells)
	if trimRight {
		for end > 0 && l.cells[end-1].text == "" && l.cells[end-1].width == 1 {
			end--
		}
	}
	out := make([]byte, 0, end)
	for _, cell := range l.cells[:end] {
		switch {
		case cell.width == 0:
		case cell.text == "":
			out = append(out, ' ')
		default:
			out = append(out, cell.text...)
		}
	}
	return string(out)
}

// clear resets cells [from, to) to null cells, repairing split wide pairs.
func (l *vtLine) clear(from, to int) {
	if from < 0 {
		from = 0
	}
	if to > len(l.cells) {
		to = len(l.cells)
	}
	for i := from; i < to; i++ {
		l.cells[i] = vtCell{width: 1}
	}
	l.repair(from)
	l.repair(to)
}

// repair nulls a wide character split at boundary i.
func (l *vtLine) repair(i int) {
	if i > 0 && i < len(l.cells) && l.cells[i].width == 0 {
		l.cells[i] = vtCell{width: 1}
		if l.cells[i-1].width == 2 {
			l.cells[i-1] = vtCell{width: 1}
		}
	}
	if i > 0 && i <= len(l.cells) && l.cells[i-1].width == 2 && (i == len(l.cells) || l.cells[i].width != 0) {
		l.cells[i-1] = vtCell{width: 1}
	}
}

// vtMarker is an xterm IMarker: an absolute row that follows trimming.
type vtMarker struct {
	line     int
	disposed bool
}

type vtBuffer struct {
	alternate      bool
	lines          []*vtLine
	ybase          int
	x, y           int
	savedX, savedY int
	scrollTop      int
	scrollBottom   int
	maxLength      int
	markers        []*vtMarker
}

func newVTBuffer(cols, rows, scrollback int, alternate bool) *vtBuffer {
	b := &vtBuffer{alternate: alternate, scrollBottom: rows - 1, maxLength: rows + scrollback}
	if alternate {
		b.maxLength = rows
	}
	for i := 0; i < rows; i++ {
		b.lines = append(b.lines, newVTLine(cols))
	}
	return b
}

func (b *vtBuffer) trim(n int) {
	if n <= 0 {
		return
	}
	b.lines = b.lines[n:]
	kept := b.markers[:0]
	for _, marker := range b.markers {
		marker.line -= n
		if marker.line < 0 {
			marker.disposed = true
			continue
		}
		kept = append(kept, marker)
	}
	b.markers = kept
}

func (b *vtBuffer) clearMarkers() {
	for _, marker := range b.markers {
		marker.disposed = true
	}
	b.markers = nil
}

const (
	vtGround = iota
	vtEscape
	vtEscapeSkip
	vtCSI
	vtString
	vtStringEscape
)

// vtScreen is the emulator: a normal and an alternate buffer.
type vtScreen struct {
	cols, rows int
	scrollback int
	normal     *vtBuffer
	alt        *vtBuffer
	active     *vtBuffer
	autowrap   bool

	state   int
	params  []int
	private rune
	inter   bool
}

func newVTScreen(cols, rows, scrollback int) *vtScreen {
	s := &vtScreen{cols: cols, rows: rows, scrollback: scrollback, autowrap: true}
	s.normal = newVTBuffer(cols, rows, scrollback, false)
	s.alt = newVTBuffer(cols, rows, 0, true)
	s.active = s.normal
	return s
}

func (s *vtScreen) line() *vtLine {
	b := s.active
	line := b.lines[b.ybase+b.y]
	line.ensure(s.cols)
	return line
}

// Write applies decoded terminal output.
func (s *vtScreen) Write(data string) {
	for _, r := range data {
		switch s.state {
		case vtGround:
			s.ground(r)
		case vtEscape:
			s.escape(r)
		case vtEscapeSkip:
			s.state = vtGround
		case vtCSI:
			s.csi(r)
		case vtString:
			switch r {
			case 0x07, 0x9c:
				s.state = vtGround
			case 0x1b:
				s.state = vtStringEscape
			}
		case vtStringEscape:
			if r == '\\' {
				s.state = vtGround
			} else {
				s.state = vtEscape
				s.escape(r)
			}
		}
	}
}

func (s *vtScreen) execute(r rune) bool {
	b := s.active
	switch r {
	case '\b':
		if b.x >= s.cols {
			b.x = s.cols - 1
		}
		if b.x > 0 {
			b.x--
		}
	case '\t':
		if b.x >= s.cols {
			b.x = s.cols - 1
		}
		b.x = min((b.x/8+1)*8, s.cols-1)
	case '\n', '\v', '\f':
		s.index()
	case '\r':
		b.x = 0
	default:
		return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0)
	}
	return true
}

func (s *vtScreen) ground(r rune) {
	switch r {
	case 0x1b:
		s.state = vtEscape
		return
	case 0x9b:
		s.beginCSI()
		return
	case 0x90, 0x98, 0x9d, 0x9e, 0x9f:
		s.state = vtString
		return
	}
	if s.execute(r) {
		return
	}
	s.print(r)
}

func (s *vtScreen) escape(r rune) {
	s.state = vtGround
	b := s.active
	switch r {
	case '[':
		s.beginCSI()
	case ']', 'P', 'X', '^', '_':
		s.state = vtString
	case '(', ')', '*', '+', '-', '.', '/', '#', '%', ' ':
		s.state = vtEscapeSkip
	case '7':
		b.savedX, b.savedY = b.x, b.y
	case '8':
		b.x, b.y = min(b.savedX, s.cols-1), min(b.savedY, s.rows-1)
	case 'D':
		s.index()
	case 'E':
		b.x = 0
		s.index()
	case 'M':
		s.reverseIndex()
	case 'c':
		s.reset()
	case 0x1b:
		s.state = vtEscape
	}
}

func (s *vtScreen) reset() {
	*s = *newVTScreen(s.cols, s.rows, s.scrollback)
}

func (s *vtScreen) beginCSI() {
	s.state = vtCSI
	s.params = s.params[:0]
	s.params = append(s.params, -1)
	s.private = 0
	s.inter = false
}

func (s *vtScreen) csi(r rune) {
	switch {
	case r >= '0' && r <= '9':
		last := len(s.params) - 1
		if s.params[last] < 0 {
			s.params[last] = 0
		}
		if s.params[last] < 1<<20 {
			s.params[last] = s.params[last]*10 + int(r-'0')
		}
	case r == ';' || r == ':':
		s.params = append(s.params, -1)
	case r == '?' || r == '>' || r == '<' || r == '=':
		s.private = r
	case r >= 0x20 && r <= 0x2f:
		s.inter = true
	case r >= 0x40 && r <= 0x7e:
		s.state = vtGround
		if !s.inter {
			s.dispatch(r)
		}
	case r == 0x1b:
		s.state = vtEscape
	default:
		s.execute(r)
	}
}

// param is parameter i with xterm's default (0 or absent → def).
func (s *vtScreen) param(i, def int) int {
	if i >= len(s.params) || s.params[i] <= 0 {
		return def
	}
	return s.params[i]
}

func (s *vtScreen) rawParam(i int) int {
	if i >= len(s.params) || s.params[i] < 0 {
		return 0
	}
	return s.params[i]
}

func (s *vtScreen) restrictX() {
	b := s.active
	b.x = max(0, min(b.x, s.cols-1))
	b.y = max(0, min(b.y, s.rows-1))
}

func (s *vtScreen) dispatch(final rune) {
	b := s.active
	if s.private == '?' {
		if final == 'h' || final == 'l' {
			for i := range s.params {
				s.privateMode(s.rawParam(i), final == 'h')
			}
		}
		return
	}
	if s.private != 0 {
		return
	}
	n := s.param(0, 1)
	switch final {
	case 'A':
		s.restrictX()
		b.y = max(b.y-n, 0)
		if b.y < b.scrollTop && b.y+n >= b.scrollTop {
			b.y = b.scrollTop
		}
	case 'B', 'e':
		s.restrictX()
		b.y = min(b.y+n, s.rows-1)
	case 'C', 'a':
		s.restrictX()
		b.x = min(b.x+n, s.cols-1)
	case 'D':
		s.restrictX()
		b.x = max(b.x-n, 0)
	case 'E':
		b.x = 0
		b.y = min(b.y+n, s.rows-1)
	case 'F':
		b.x = 0
		b.y = max(b.y-n, 0)
	case 'G', '`':
		b.x = min(n-1, s.cols-1)
		s.restrictX()
	case 'd':
		b.y = min(n-1, s.rows-1)
		s.restrictX()
	case 'H', 'f':
		b.y = min(s.param(0, 1)-1, s.rows-1)
		b.x = min(s.param(1, 1)-1, s.cols-1)
	case 'J':
		s.eraseInDisplay(s.rawParam(0))
	case 'K':
		s.eraseInLine(s.rawParam(0))
	case 'L':
		s.insertLines(n)
	case 'M':
		s.deleteLines(n)
	case 'P':
		s.restrictX()
		line := s.line()
		end := s.cols
		count := min(n, end-b.x)
		copy(line.cells[b.x:end], line.cells[b.x+count:end])
		line.clear(end-count, end)
		line.repair(b.x)
	case '@':
		s.restrictX()
		line := s.line()
		end := s.cols
		count := min(n, end-b.x)
		copy(line.cells[b.x+count:end], line.cells[b.x:end-count])
		line.clear(b.x, b.x+count)
		line.repair(end)
	case 'X':
		s.restrictX()
		s.line().clear(b.x, min(b.x+n, s.cols))
	case 'S':
		for i := 0; i < n; i++ {
			s.scrollRegionUp()
		}
	case 'T':
		for i := 0; i < n; i++ {
			s.scrollRegionDown()
		}
	case 'r':
		top, bottom := s.param(0, 1)-1, s.param(1, s.rows)-1
		if bottom > s.rows-1 {
			bottom = s.rows - 1
		}
		if top < bottom {
			b.scrollTop, b.scrollBottom = top, bottom
			b.x, b.y = 0, 0
		}
	case 's':
		b.savedX, b.savedY = b.x, b.y
	case 'u':
		b.x, b.y = min(b.savedX, s.cols-1), min(b.savedY, s.rows-1)
	}
}

func (s *vtScreen) privateMode(mode int, set bool) {
	switch mode {
	case 7:
		s.autowrap = set
	case 47, 1047:
		if set {
			s.activateAlternate()
		} else {
			s.activateNormal()
		}
	case 1049:
		if set {
			s.normal.savedX, s.normal.savedY = s.normal.x, s.normal.y
			s.activateAlternate()
		} else {
			s.activateNormal()
			s.normal.x, s.normal.y = min(s.normal.savedX, s.cols-1), min(s.normal.savedY, s.rows-1)
		}
	}
}

func (s *vtScreen) activateAlternate() {
	if s.active == s.alt {
		return
	}
	s.alt = newVTBuffer(s.cols, s.rows, 0, true)
	s.alt.x, s.alt.y = s.normal.x, s.normal.y
	s.active = s.alt
}

func (s *vtScreen) activateNormal() {
	if s.active == s.normal {
		return
	}
	s.normal.x, s.normal.y = s.alt.x, s.alt.y
	s.alt.clearMarkers()
	s.alt = newVTBuffer(s.cols, s.rows, 0, true)
	s.active = s.normal
}

// print places one printable rune at the cursor with xterm auto-wrap.
func (s *vtScreen) print(r rune) {
	b := s.active
	w := runeWidth(r)
	if w == 0 {
		s.combine(r)
		return
	}
	if w > s.cols {
		return
	}
	if b.x+w > s.cols {
		if s.autowrap {
			if b.x < s.cols {
				s.line().clear(b.x, s.cols)
			}
			b.x = 0
			s.index()
			s.line().wrapped = true
		} else {
			b.x = s.cols - w
		}
	}
	line := s.line()
	line.repair(b.x)
	line.cells[b.x] = vtCell{text: string(r), width: w}
	if w == 2 {
		line.cells[b.x+1] = vtCell{width: 0}
	}
	line.repair(b.x + w)
	b.x += w
}

// combine attaches a zero-width rune to the preceding cell.
func (s *vtScreen) combine(r rune) {
	b := s.active
	x := min(b.x, s.cols) - 1
	if x < 0 {
		return
	}
	line := s.line()
	if line.cells[x].width == 0 && x > 0 {
		x--
	}
	if line.cells[x].text == "" {
		return
	}
	line.cells[x].text += string(r)
}

func (s *vtScreen) index() {
	b := s.active
	if b.y == b.scrollBottom {
		s.scrollUp()
	} else if b.y < s.rows-1 {
		b.y++
	}
	if b.x >= s.cols {
		b.x--
	}
}

func (s *vtScreen) reverseIndex() {
	b := s.active
	if b.y == b.scrollTop {
		s.scrollRegionDown()
	} else if b.y > 0 {
		b.y--
	}
}

// scrollUp is xterm `scroll()`: a full-top region pushes into scrollback.
func (s *vtScreen) scrollUp() {
	b := s.active
	if b.scrollTop != 0 {
		s.scrollRegionUp()
		return
	}
	blank := newVTLine(s.cols)
	bottom := b.ybase + b.scrollBottom
	b.lines = insertLine(b.lines, bottom+1, blank)
	if len(b.lines) > b.maxLength {
		b.trim(len(b.lines) - b.maxLength)
	} else {
		b.ybase++
	}
}

// scrollRegionUp deletes the region's top row and inserts a blank bottom row.
func (s *vtScreen) scrollRegionUp() {
	b := s.active
	top, bottom := b.ybase+b.scrollTop, b.ybase+b.scrollBottom
	b.lines = append(b.lines[:top:top], b.lines[top+1:]...)
	b.lines = insertLine(b.lines, bottom, newVTLine(s.cols))
}

func (s *vtScreen) scrollRegionDown() {
	b := s.active
	top, bottom := b.ybase+b.scrollTop, b.ybase+b.scrollBottom
	b.lines = append(b.lines[:bottom:bottom], b.lines[bottom+1:]...)
	b.lines = insertLine(b.lines, top, newVTLine(s.cols))
}

func insertLine(lines []*vtLine, at int, line *vtLine) []*vtLine {
	lines = append(lines, nil)
	copy(lines[at+1:], lines[at:])
	lines[at] = line
	return lines
}

func (s *vtScreen) insertLines(n int) {
	b := s.active
	if b.y < b.scrollTop || b.y > b.scrollBottom {
		return
	}
	s.restrictX()
	row, bottom := b.ybase+b.y, b.ybase+b.scrollBottom
	for i := 0; i < n && row+i <= bottom; i++ {
		b.lines = append(b.lines[:bottom:bottom], b.lines[bottom+1:]...)
		b.lines = insertLine(b.lines, row, newVTLine(s.cols))
	}
	b.x = 0
}

func (s *vtScreen) deleteLines(n int) {
	b := s.active
	if b.y < b.scrollTop || b.y > b.scrollBottom {
		return
	}
	s.restrictX()
	row, bottom := b.ybase+b.y, b.ybase+b.scrollBottom
	for i := 0; i < n && row+i <= bottom; i++ {
		b.lines = append(b.lines[:row:row], b.lines[row+1:]...)
		b.lines = insertLine(b.lines, bottom, newVTLine(s.cols))
	}
	b.x = 0
}

func (s *vtScreen) resetLine(row int) {
	line := s.active.lines[row]
	line.clear(0, len(line.cells))
	line.wrapped = false
}

func (s *vtScreen) eraseInDisplay(mode int) {
	b := s.active
	s.restrictX()
	switch mode {
	case 0:
		s.eraseInLine(0)
		if b.y+1 < s.rows {
			b.lines[b.ybase+b.y+1].wrapped = false
		}
		for y := b.y + 1; y < s.rows; y++ {
			s.resetLine(b.ybase + y)
		}
	case 1:
		s.eraseInLine(1)
		for y := 0; y < b.y; y++ {
			s.resetLine(b.ybase + y)
		}
	case 2:
		for y := 0; y < s.rows; y++ {
			s.resetLine(b.ybase + y)
		}
	case 3:
		if b.ybase > 0 {
			b.trim(b.ybase)
			b.ybase = 0
		}
	}
}

func (s *vtScreen) eraseInLine(mode int) {
	b := s.active
	s.restrictX()
	line := s.line()
	switch mode {
	case 0:
		line.clear(b.x, len(line.cells))
	case 1:
		line.clear(0, b.x+1)
	case 2:
		line.clear(0, len(line.cells))
	}
}

// Resize changes the dimensions without reflowing rows: narrower rows keep
// their cells (rendered as one logical line); added rows come from
// scrollback first, removed rows drop blank rows below the cursor first.
func (s *vtScreen) Resize(cols, rows int) {
	for _, b := range []*vtBuffer{s.normal, s.alt} {
		resizeRows(b, s.rows, rows)
		if b.alternate {
			b.maxLength = rows
		} else {
			b.maxLength = rows + s.scrollback
		}
		if len(b.lines) > b.maxLength {
			over := len(b.lines) - b.maxLength
			b.trim(over)
			b.ybase = max(0, b.ybase-over)
		}
		b.scrollTop, b.scrollBottom = 0, rows-1
		b.x, b.y = max(0, min(b.x, cols-1)), max(0, min(b.y, rows-1))
	}
	s.cols, s.rows = cols, rows
}

func resizeRows(b *vtBuffer, from, to int) {
	for rows := from; rows < to; rows++ {
		if !b.alternate && b.ybase > 0 && len(b.lines) <= b.ybase+rows {
			b.ybase--
			b.y++
			continue
		}
		if len(b.lines) < b.ybase+rows+1 {
			b.lines = append(b.lines, newVTLine(0))
		}
	}
	for rows := from; rows > to; rows-- {
		last := len(b.lines) - 1
		if last > b.ybase+b.y && b.lines[last].translate(true) == "" {
			b.lines = b.lines[:last]
			continue
		}
		b.ybase++
		b.y = max(0, b.y-1)
	}
}

// runeWidth is the cell width: 0 for combining and format runes, 2 for East
// Asian wide and fullwidth runes, else 1.
func runeWidth(r rune) int {
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) || (r >= 0x1160 && r <= 0x11ff) || r == 0x200b {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}
