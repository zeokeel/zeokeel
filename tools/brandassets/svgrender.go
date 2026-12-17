package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
)

// 迷你 SVG 光栅化器（只用标准库）：只支持品牌 logo 用到的子集——
// <rect>（含 rx 圆角）、<circle>、<path>（M/L/H/V/C/S/Q/T/Z 及其相对形式）、
// 纯色与 <linearGradient>（userSpaceOnUse，<stop> 可带 stop-color/stop-opacity/style）、
// <g transform="translate(...) scale(...)">。
// 这样 brand/logo.svg 与 brand/logo-dark.svg 可以在构建时直接派生出全部 PNG，不引入外部依赖或系统工具。
// 遇到不支持的语法会返回错误（OEM 换 logo 时需保持同样的简单结构，见 brand/README.md）。

type pt struct{ x, y float64 }

// affine 是 2D 仿射变换：x' = a*x + c*y + e，y' = b*x + d*y + f。
type affine struct{ a, b, c, d, e, f float64 }

func identity() affine { return affine{a: 1, d: 1} }

// mul 返回「先应用 n，再应用 m」的复合变换。
func (m affine) mul(n affine) affine {
	return affine{
		a: m.a*n.a + m.c*n.b,
		b: m.b*n.a + m.d*n.b,
		c: m.a*n.c + m.c*n.d,
		d: m.b*n.c + m.d*n.d,
		e: m.a*n.e + m.c*n.f + m.e,
		f: m.b*n.e + m.d*n.f + m.f,
	}
}

func (m affine) apply(p pt) pt {
	return pt{x: m.a*p.x + m.c*p.y + m.e, y: m.b*p.x + m.d*p.y + m.f}
}

type paintKind int

const (
	paintNone paintKind = iota
	paintSolid
	paintLinearGradient
)

type gradStop struct {
	offset float64
	col    color.NRGBA
}

type paint struct {
	kind  paintKind
	solid color.NRGBA
	g0    pt // 渐变起止点（根 viewBox 坐标，已应用 <g> 变换）
	g1    pt
	stops []gradStop
}

// logoShape 是已解析、按文档顺序绘制的图形：多边形为根 viewBox 坐标。
type logoShape struct {
	paint paint
	polys [][]pt
}

type logoSVG struct {
	width, height float64
	shapes        []logoShape
}

type rawGradient struct {
	x1, y1, x2, y2 float64
	stops          []gradStop
}

type rawShape struct {
	fill      string
	polys     [][]pt // 元素局部坐标
	transform affine
}

// parseLogoSVG 解析 logo SVG 并解析渐变引用；返回根坐标下的图形列表。
func parseLogoSVG(data []byte) (*logoSVG, error) {
	p := &parser{grads: map[string]rawGradient{}, cur: identity()}
	if err := p.parse(data); err != nil {
		return nil, err
	}
	if p.vbW <= 0 || p.vbH <= 0 {
		return nil, fmt.Errorf("svg 缺少有效的 viewBox/width/height")
	}
	out := &logoSVG{width: p.vbW, height: p.vbH}
	for _, rs := range p.shapes {
		fill := strings.TrimSpace(rs.fill)
		if fill == "" || strings.EqualFold(fill, "none") {
			continue
		}
		var sh logoShape
		for _, poly := range rs.polys {
			rp := make([]pt, len(poly))
			for i, q := range poly {
				rp[i] = rs.transform.apply(q)
			}
			sh.polys = append(sh.polys, rp)
		}
		switch {
		case strings.HasPrefix(fill, "url(#"):
			id := strings.TrimSuffix(strings.TrimPrefix(fill, "url(#"), ")")
			g, ok := p.grads[id]
			if !ok {
				return nil, fmt.Errorf("找不到渐变 %q", id)
			}
			sh.paint = paint{
				kind:  paintLinearGradient,
				g0:    rs.transform.apply(pt{x: g.x1, y: g.y1}),
				g1:    rs.transform.apply(pt{x: g.x2, y: g.y2}),
				stops: append([]gradStop(nil), g.stops...),
			}
		default:
			c, err := parseHexColor(fill)
			if err != nil {
				return nil, fmt.Errorf("fill %q: %w", fill, err)
			}
			sh.paint = paint{kind: paintSolid, solid: c}
		}
		out.shapes = append(out.shapes, sh)
	}
	if len(out.shapes) == 0 {
		return nil, fmt.Errorf("svg 中没有可绘制的图形")
	}
	return out, nil
}

type parser struct {
	grads     map[string]rawGradient
	shapes    []rawShape
	cur       affine
	stack     []affine
	curGrad   *rawGradient
	curGradID string
	vbW, vbH  float64
}

func (p *parser) parse(data []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("解析 SVG: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			attr := func(k string) string {
				for _, a := range t.Attr {
					if a.Name.Local == k {
						return a.Value
					}
				}
				return ""
			}
			switch t.Name.Local {
			case "svg":
				if vb := parseNumbers(attr("viewBox")); len(vb) == 4 && vb[2] > 0 && vb[3] > 0 {
					p.vbW, p.vbH = vb[2], vb[3]
				} else if w, h := parseNumbers(attr("width")), parseNumbers(attr("height")); len(w) > 0 && len(h) > 0 && w[0] > 0 && h[0] > 0 {
					p.vbW, p.vbH = w[0], h[0]
				}
			case "linearGradient":
				g := rawGradient{x2: 1}
				if v := parseNum(attr("x1")); v != 0 || attr("x1") != "" {
					g.x1 = v
				}
				if v := parseNum(attr("y1")); v != 0 || attr("y1") != "" {
					g.y1 = v
				}
				if v := parseNum(attr("x2")); v != 0 || attr("x2") != "" {
					g.x2 = v
				}
				if v := parseNum(attr("y2")); v != 0 || attr("y2") != "" {
					g.y2 = v
				}
				p.curGrad = &g
				p.curGradID = attr("id")
			case "stop":
				if p.curGrad != nil {
					p.curGrad.stops = append(p.curGrad.stops, parseStop(attr)...)
				}
			case "g":
				tr, err := parseTransform(attr("transform"))
				if err != nil {
					return fmt.Errorf("g transform %q: %w", attr("transform"), err)
				}
				p.stack = append(p.stack, p.cur)
				p.cur = p.cur.mul(tr)
			case "rect":
				poly, err := parseRect(attr)
				if err != nil {
					return err
				}
				p.shapes = append(p.shapes, rawShape{fill: attr("fill"), polys: [][]pt{poly}, transform: p.cur})
			case "circle":
				cx, cy, r := parseNum(attr("cx")), parseNum(attr("cy")), parseNum(attr("r"))
				if r <= 0 {
					return fmt.Errorf("circle 半径无效: %q", attr("r"))
				}
				p.shapes = append(p.shapes, rawShape{fill: attr("fill"), polys: [][]pt{circlePoly(cx, cy, r, 192)}, transform: p.cur})
			case "path":
				polys, err := parsePathPolygons(attr("d"), 0.5)
				if err != nil {
					return fmt.Errorf("path d: %w", err)
				}
				p.shapes = append(p.shapes, rawShape{fill: attr("fill"), polys: polys, transform: p.cur})
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "linearGradient":
				if p.curGradID != "" {
					p.grads[p.curGradID] = *p.curGrad
				}
				p.curGrad = nil
				p.curGradID = ""
			case "g":
				if n := len(p.stack); n > 0 {
					p.cur = p.stack[n-1]
					p.stack = p.stack[:n-1]
				}
			}
		}
	}
}

func parseStop(attr func(string) string) []gradStop {
	offset := 0.0
	if v := strings.TrimSpace(attr("offset")); v != "" {
		if strings.HasSuffix(v, "%") {
			offset = parseNum(strings.TrimSuffix(v, "%")) / 100
		} else {
			offset = parseNum(v)
		}
	}
	col := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	opacity := 1.0
	setColor := func(v string) {
		if c, err := parseHexColor(strings.TrimSpace(v)); err == nil {
			col = c
		}
	}
	// style="stop-opacity:1; stop-color:#37E7FE"
	for _, part := range strings.Split(attr("style"), ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "stop-color":
			setColor(v)
		case "stop-opacity":
			opacity = parseNum(strings.TrimSpace(v))
		}
	}
	if v := attr("stop-color"); v != "" {
		setColor(v)
	}
	if v := attr("stop-opacity"); v != "" {
		opacity = parseNum(v)
	}
	col.A = uint8(math.Round(clamp01(opacity) * 255))
	return []gradStop{{offset: clamp01(offset), col: col}}
}

func parseRect(attr func(string) string) ([]pt, error) {
	x, y := parseNum(attr("x")), parseNum(attr("y"))
	w, h := parseNum(attr("width")), parseNum(attr("height"))
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("rect 尺寸无效: %q x %q", attr("width"), attr("height"))
	}
	rx := parseNum(attr("rx"))
	if ry := parseNum(attr("ry")); ry > 0 && rx <= 0 {
		rx = ry
	}
	if rx > w/2 {
		rx = w / 2
	}
	if rx > h/2 {
		rx = h / 2
	}
	return roundedRectPoly(x, y, w, h, rx), nil
}

// roundedRectPoly 生成圆角矩形多边形（局部坐标，顺时针）；rx=0 时为普通矩形。
func roundedRectPoly(x, y, w, h, rx float64) []pt {
	if rx <= 0 {
		return []pt{{x, y}, {x + w, y}, {x + w, y + h}, {x, y + h}}
	}
	const seg = 16
	corners := []struct{ cx, cy, start float64 }{
		{x + w - rx, y + rx, -math.Pi / 2},
		{x + w - rx, y + h - rx, 0},
		{x + rx, y + h - rx, math.Pi / 2},
		{x + rx, y + rx, math.Pi},
	}
	pts := make([]pt, 0, 4*(seg+1))
	for _, c := range corners {
		for i := 0; i <= seg; i++ {
			a := c.start + (math.Pi/2)*float64(i)/float64(seg)
			pts = append(pts, pt{x: c.cx + rx*math.Cos(a), y: c.cy + rx*math.Sin(a)})
		}
	}
	return pts
}

func circlePoly(cx, cy, r float64, seg int) []pt {
	pts := make([]pt, seg)
	for i := range seg {
		a := 2 * math.Pi * float64(i) / float64(seg)
		pts[i] = pt{x: cx + r*math.Cos(a), y: cy + r*math.Sin(a)}
	}
	return pts
}

func parseTransform(s string) (affine, error) {
	m := identity()
	s = strings.TrimSpace(s)
	if s == "" {
		return m, nil
	}
	for i := 0; i < len(s); {
		for i < len(s) && (s[i] == ' ' || s[i] == ',' || s[i] == '\t' || s[i] == '\n') {
			i++
		}
		if i >= len(s) {
			break
		}
		j := i
		for j < len(s) && ((s[j] >= 'a' && s[j] <= 'z') || (s[j] >= 'A' && s[j] <= 'Z')) {
			j++
		}
		name := s[i:j]
		for j < len(s) && s[j] != '(' {
			j++
		}
		if j >= len(s) {
			return m, fmt.Errorf("变换缺少括号")
		}
		k := strings.IndexByte(s[j:], ')')
		if k < 0 {
			return m, fmt.Errorf("变换缺少右括号")
		}
		nums := parseNumbers(s[j+1 : j+k])
		switch name {
		case "translate":
			if len(nums) == 0 {
				return m, fmt.Errorf("translate 缺少参数")
			}
			ty := 0.0
			if len(nums) > 1 {
				ty = nums[1]
			}
			m = m.mul(affine{a: 1, d: 1, e: nums[0], f: ty})
		case "scale":
			if len(nums) == 0 {
				return m, fmt.Errorf("scale 缺少参数")
			}
			sy := nums[0]
			if len(nums) > 1 {
				sy = nums[1]
			}
			m = m.mul(affine{a: nums[0], d: sy})
		default:
			return m, fmt.Errorf("不支持的变换 %q", name)
		}
		i = j + k + 1
	}
	return m, nil
}

func parseNumbers(s string) []float64 {
	s = strings.ReplaceAll(s, ",", " ")
	fields := strings.Fields(s)
	out := make([]float64, 0, len(fields))
	for _, f := range fields {
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			continue
		}
		out = append(out, v)
	}
	return out
}

func parseNum(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "px")), 64)
	return v
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func parseHexColor(s string) (color.NRGBA, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "#") {
		return color.NRGBA{}, fmt.Errorf("只支持 #RRGGBB/#RGB 颜色")
	}
	h := s[1:]
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if len(h) != 6 {
		return color.NRGBA{}, fmt.Errorf("颜色 %q 不是 3 或 6 位十六进制", s)
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return color.NRGBA{}, fmt.Errorf("颜色 %q 非法: %w", s, err)
	}
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}, nil
}

// ---- path 解析 ----

type pathTok struct {
	cmd byte    // 非 0 表示命令
	num float64 // cmd == 0 时为数字
}

func tokenizePath(d string) ([]pathTok, error) {
	var out []pathTok
	for i := 0; i < len(d); {
		c := d[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' {
			i++
			continue
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			out = append(out, pathTok{cmd: c})
			i++
			continue
		}
		start := i
		if c == '+' || c == '-' {
			i++
		}
		for i < len(d) && d[i] >= '0' && d[i] <= '9' {
			i++
		}
		if i < len(d) && d[i] == '.' {
			i++
			for i < len(d) && d[i] >= '0' && d[i] <= '9' {
				i++
			}
		}
		if i < len(d) && (d[i] == 'e' || d[i] == 'E') {
			i++
			if i < len(d) && (d[i] == '+' || d[i] == '-') {
				i++
			}
			for i < len(d) && d[i] >= '0' && d[i] <= '9' {
				i++
			}
		}
		if i == start {
			return nil, fmt.Errorf("无法解析路径片段 %q", d[start:min(len(d), start+8)])
		}
		v, err := strconv.ParseFloat(d[start:i], 64)
		if err != nil {
			return nil, fmt.Errorf("路径数字 %q: %w", d[start:i], err)
		}
		out = append(out, pathTok{num: v})
	}
	return out, nil
}

func flattenCubic(out *[]pt, p0, p1, p2, p3 pt, tol float64, depth int) {
	if depth >= 12 || (distToLine(p1, p0, p3) <= tol && distToLine(p2, p0, p3) <= tol) {
		*out = append(*out, p3)
		return
	}
	mid := func(a, b pt) pt { return pt{x: (a.x + b.x) / 2, y: (a.y + b.y) / 2} }
	p01, p12, p23 := mid(p0, p1), mid(p1, p2), mid(p2, p3)
	p012, p123 := mid(p01, p12), mid(p12, p23)
	p0123 := mid(p012, p123)
	flattenCubic(out, p0, p01, p012, p0123, tol, depth+1)
	flattenCubic(out, p0123, p123, p23, p3, tol, depth+1)
}

func distToLine(p, a, b pt) float64 {
	dx, dy := b.x-a.x, b.y-a.y
	l2 := dx*dx + dy*dy
	if l2 == 0 {
		return math.Hypot(p.x-a.x, p.y-a.y)
	}
	t := ((p.x-a.x)*dx + (p.y-a.y)*dy) / l2
	return math.Hypot(p.x-(a.x+t*dx), p.y-(a.y+t*dy))
}

// parsePathPolygons 把 path d 解析为若干多边形（局部坐标，曲线已按 tol 展平）。
func parsePathPolygons(d string, tol float64) ([][]pt, error) {
	toks, err := tokenizePath(d)
	if err != nil {
		return nil, err
	}
	var polys [][]pt
	var poly []pt
	var cur, start pt
	var prevC2, prevQ pt
	var prevCmd byte
	flush := func() {
		if len(poly) > 0 {
			polys = append(polys, poly)
			poly = nil
		}
	}
	lineTo := func(p pt) {
		poly = append(poly, p)
		cur = p
	}
	i := 0
	need := func(n int) bool { return i+n <= len(toks) }
	nums := func(n int) ([]float64, error) {
		if !need(n) {
			return nil, fmt.Errorf("命令 %c 参数不足", prevCmd)
		}
		out := make([]float64, n)
		for k := range n {
			if toks[i+k].cmd != 0 {
				return nil, fmt.Errorf("命令 %c 参数不足", prevCmd)
			}
			out[k] = toks[i+k].num
		}
		i += n
		return out, nil
	}
	for i < len(toks) {
		if toks[i].cmd == 0 {
			return nil, fmt.Errorf("路径中出现意外数字 %v", toks[i].num)
		}
		cmd := toks[i].cmd
		i++
		rel := cmd >= 'a' && cmd <= 'z'
		up := cmd
		if rel {
			up = cmd - 'a' + 'A'
		}
		switch up {
		case 'M':
			first := true
			for i < len(toks) && toks[i].cmd == 0 {
				v, err := nums(2)
				if err != nil {
					return nil, err
				}
				p := pt{x: v[0], y: v[1]}
				if rel {
					p.x += cur.x
					p.y += cur.y
				}
				if first {
					flush()
					start = p
					poly = append(poly, p)
					cur = p
					first = false
				} else {
					lineTo(p)
				}
			}
			if first {
				return nil, fmt.Errorf("m 命令缺少坐标")
			}
		case 'L':
			for i < len(toks) && toks[i].cmd == 0 {
				v, err := nums(2)
				if err != nil {
					return nil, err
				}
				p := pt{x: v[0], y: v[1]}
				if rel {
					p.x += cur.x
					p.y += cur.y
				}
				lineTo(p)
			}
		case 'H':
			for i < len(toks) && toks[i].cmd == 0 {
				v, err := nums(1)
				if err != nil {
					return nil, err
				}
				x := v[0]
				if rel {
					x += cur.x
				}
				lineTo(pt{x: x, y: cur.y})
			}
		case 'V':
			for i < len(toks) && toks[i].cmd == 0 {
				v, err := nums(1)
				if err != nil {
					return nil, err
				}
				y := v[0]
				if rel {
					y += cur.y
				}
				lineTo(pt{x: cur.x, y: y})
			}
		case 'C', 'S':
			for i < len(toks) && toks[i].cmd == 0 {
				if up == 'C' {
					v, err := nums(6)
					if err != nil {
						return nil, err
					}
					c1, c2, end := pt{x: v[0], y: v[1]}, pt{x: v[2], y: v[3]}, pt{x: v[4], y: v[5]}
					if rel {
						c1 = pt{c1.x + cur.x, c1.y + cur.y}
						c2 = pt{c2.x + cur.x, c2.y + cur.y}
						end = pt{end.x + cur.x, end.y + cur.y}
					}
					flattenCubic(&poly, cur, c1, c2, end, tol, 0)
					prevC2 = c2
					cur = end
				} else {
					v, err := nums(4)
					if err != nil {
						return nil, err
					}
					c1 := cur
					if prevCmd == 'C' || prevCmd == 'S' {
						c1 = pt{x: 2*cur.x - prevC2.x, y: 2*cur.y - prevC2.y}
					}
					c2, end := pt{x: v[0], y: v[1]}, pt{x: v[2], y: v[3]}
					if rel {
						c2 = pt{c2.x + cur.x, c2.y + cur.y}
						end = pt{end.x + cur.x, end.y + cur.y}
					}
					flattenCubic(&poly, cur, c1, c2, end, tol, 0)
					prevC2 = c2
					cur = end
				}
				prevCmd = up
			}
		case 'Q', 'T':
			for i < len(toks) && toks[i].cmd == 0 {
				var qc, end pt
				if up == 'Q' {
					v, err := nums(4)
					if err != nil {
						return nil, err
					}
					qc, end = pt{x: v[0], y: v[1]}, pt{x: v[2], y: v[3]}
					if rel {
						qc = pt{qc.x + cur.x, qc.y + cur.y}
						end = pt{end.x + cur.x, end.y + cur.y}
					}
				} else {
					v, err := nums(2)
					if err != nil {
						return nil, err
					}
					qc = cur
					if prevCmd == 'Q' || prevCmd == 'T' {
						qc = pt{x: 2*cur.x - prevQ.x, y: 2*cur.y - prevQ.y}
					}
					end = pt{x: v[0], y: v[1]}
					if rel {
						end = pt{end.x + cur.x, end.y + cur.y}
					}
				}
				c1 := pt{x: cur.x + 2.0/3*(qc.x-cur.x), y: cur.y + 2.0/3*(qc.y-cur.y)}
				c2 := pt{x: end.x + 2.0/3*(qc.x-end.x), y: end.y + 2.0/3*(qc.y-end.y)}
				flattenCubic(&poly, cur, c1, c2, end, tol, 0)
				prevQ = qc
				cur = end
				prevCmd = up
			}
		case 'Z':
			if len(poly) > 0 {
				if poly[len(poly)-1] != start {
					poly = append(poly, start)
				}
				flush()
			}
			cur = start
		default:
			return nil, fmt.Errorf("不支持的路径命令 %c", cmd)
		}
		prevCmd = up
	}
	flush()
	return polys, nil
}

// ---- 光栅化 ----

func round8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}

// blendOver 把 src（直通 alpha）叠在 dst 上。
func blendOver(dst, src color.NRGBA) color.NRGBA {
	if src.A == 0 {
		return dst
	}
	if src.A == 255 {
		return src
	}
	sa := float64(src.A) / 255
	da := float64(dst.A) / 255
	oa := sa + da*(1-sa)
	if oa == 0 {
		return color.NRGBA{}
	}
	r := (float64(src.R)*sa + float64(dst.R)*da*(1-sa)) / oa
	g := (float64(src.G)*sa + float64(dst.G)*da*(1-sa)) / oa
	b := (float64(src.B)*sa + float64(dst.B)*da*(1-sa)) / oa
	return color.NRGBA{R: round8(r), G: round8(g), B: round8(b), A: round8(oa * 255)}
}

func gradientColor(stops []gradStop, t float64) color.NRGBA {
	if len(stops) == 0 {
		return color.NRGBA{A: 255}
	}
	t = clamp01(t)
	if t <= stops[0].offset {
		return stops[0].col
	}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i].offset {
			a, b := stops[i-1], stops[i]
			span := b.offset - a.offset
			u := 0.0
			if span > 0 {
				u = (t - a.offset) / span
			}
			return color.NRGBA{
				R: round8(float64(a.col.R) + (float64(b.col.R)-float64(a.col.R))*u),
				G: round8(float64(a.col.G) + (float64(b.col.G)-float64(a.col.G))*u),
				B: round8(float64(a.col.B) + (float64(b.col.B)-float64(a.col.B))*u),
				A: round8(float64(a.col.A) + (float64(b.col.A)-float64(a.col.A))*u),
			}
		}
	}
	return stops[len(stops)-1].col
}

// fillShape 在超采样缓冲区里用非零环绕规则填充一个图形。
func fillShape(buf *image.NRGBA, sh logoShape, k, ox, oy float64) {
	W := buf.Bounds().Dx()
	// 变换到缓冲区坐标
	polys := make([][]pt, len(sh.polys))
	for i, poly := range sh.polys {
		bp := make([]pt, len(poly))
		for j, q := range poly {
			bp[j] = pt{x: ox + k*q.x, y: oy + k*q.y}
		}
		polys[i] = bp
	}
	// 渐变端点也在缓冲区坐标
	var gx0, gy0, gdx, gdy, gden float64
	grad := sh.paint.kind == paintLinearGradient
	if grad {
		gx0, gy0 = ox+k*sh.paint.g0.x, oy+k*sh.paint.g0.y
		gdx, gdy = k*(sh.paint.g1.x-sh.paint.g0.x), k*(sh.paint.g1.y-sh.paint.g0.y)
		gden = gdx*gdx + gdy*gdy
	}
	paintAt := func(x, y float64) color.NRGBA {
		if !grad {
			return sh.paint.solid
		}
		t := 0.0
		if gden > 0 {
			t = ((x-gx0)*gdx + (y-gy0)*gdy) / gden
		}
		return gradientColor(sh.paint.stops, t)
	}
	type crossing struct {
		x   float64
		dir int
	}
	crosses := make([]crossing, 0, 64)
	for row := 0; row < W; row++ {
		sy := float64(row) + 0.5
		crosses = crosses[:0]
		for _, poly := range polys {
			n := len(poly)
			for i := 0; i < n; i++ {
				p, q := poly[i], poly[(i+1)%n]
				if p.y == q.y {
					continue
				}
				var dir int
				if p.y <= sy && sy < q.y {
					dir = 1
				} else if q.y <= sy && sy < p.y {
					dir = -1
				} else {
					continue
				}
				x := p.x + (sy-p.y)*(q.x-p.x)/(q.y-p.y)
				crosses = append(crosses, crossing{x: x, dir: dir})
			}
		}
		if len(crosses) == 0 {
			continue
		}
		sort.Slice(crosses, func(i, j int) bool { return crosses[i].x < crosses[j].x })
		winding := 0
		inSpan := false
		startX := 0.0
		fillSpan := func(x0, x1 float64) {
			px0 := int(math.Ceil(x0 - 0.5))
			px1 := int(math.Floor(x1 - 0.5))
			if px0 < 0 {
				px0 = 0
			}
			if px1 >= W {
				px1 = W - 1
			}
			for x := px0; x <= px1; x++ {
				c := paintAt(float64(x)+0.5, sy)
				if c.A == 0 {
					continue
				}
				if c.A == 255 {
					buf.SetNRGBA(x, row, c)
				} else {
					buf.SetNRGBA(x, row, blendOver(buf.NRGBAAt(x, row), c))
				}
			}
		}
		for _, c := range crosses {
			prev := winding
			winding += c.dir
			if prev == 0 && winding != 0 {
				startX = c.x
				inSpan = true
			} else if prev != 0 && winding == 0 && inSpan {
				fillSpan(startX, c.x)
				inSpan = false
			}
		}
	}
}

// downsample 把超采样缓冲区按预乘 alpha 做盒式平均，得到直通 alpha 的目标图。
func downsample(buf *image.NRGBA, size, ss int) *image.NRGBA {
	out := image.NewNRGBA(image.Rect(0, 0, size, size))
	n := float64(ss * ss)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var sr, sg, sb, sa float64
			for sy := 0; sy < ss; sy++ {
				for sx := 0; sx < ss; sx++ {
					c := buf.NRGBAAt(x*ss+sx, y*ss+sy)
					a := float64(c.A) / 255
					sr += float64(c.R) / 255 * a
					sg += float64(c.G) / 255 * a
					sb += float64(c.B) / 255 * a
					sa += a
				}
			}
			if sa == 0 {
				continue
			}
			out.SetNRGBA(x, y, color.NRGBA{
				R: round8(sr / sa * 255),
				G: round8(sg / sa * 255),
				B: round8(sb / sa * 255),
				A: round8(sa / n * 255),
			})
		}
	}
	return out
}

// rasterizeLogo 把 logo 渲染到 size×size 的透明画布（根 viewBox 居中，scale 可缩放标志）。
func rasterizeLogo(src *logoSVG, size int, scale float64) *image.NRGBA {
	if size <= 0 {
		panic("brandassets: 非法尺寸")
	}
	if scale <= 0 {
		scale = 1
	}
	ss := 4
	if size < 128 {
		ss = 8
	}
	W := size * ss
	buf := image.NewNRGBA(image.Rect(0, 0, W, W))
	maxVB := math.Max(src.width, src.height)
	k := float64(W) / maxVB * scale
	ox := (float64(W) - src.width*k) / 2
	oy := (float64(W) - src.height*k) / 2
	for _, sh := range src.shapes {
		fillShape(buf, sh, k, ox, oy)
	}
	return downsample(buf, size, ss)
}

// compositeOnBackground 把透明 logo 叠在不透明底色上（满版图标）。
func compositeOnBackground(src *image.NRGBA, bg color.NRGBA) *image.NRGBA {
	b := src.Bounds()
	out := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := src.NRGBAAt(x, y)
			a := float64(c.A) / 255
			out.SetNRGBA(x, y, color.NRGBA{
				R: round8(float64(c.R)*a + float64(bg.R)*(1-a)),
				G: round8(float64(c.G)*a + float64(bg.G)*(1-a)),
				B: round8(float64(c.B)*a + float64(bg.B)*(1-a)),
				A: 255,
			})
		}
	}
	return out
}

// fillSolid 用纯色填满整张画布。
func fillSolid(img *image.NRGBA, c color.NRGBA) {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
}

// compositeOver 把 src 以 (ox, oy) 叠到不透明的 dst 上。
func compositeOver(dst, src *image.NRGBA, ox, oy int) {
	sb := src.Bounds()
	db := dst.Bounds()
	for y := sb.Min.Y; y < sb.Max.Y; y++ {
		dy := oy + y - sb.Min.Y
		if dy < db.Min.Y || dy >= db.Max.Y {
			continue
		}
		for x := sb.Min.X; x < sb.Max.X; x++ {
			dx := ox + x - sb.Min.X
			if dx < db.Min.X || dx >= db.Max.X {
				continue
			}
			c := src.NRGBAAt(x, y)
			if c.A == 0 {
				continue
			}
			d := dst.NRGBAAt(dx, dy)
			a := float64(c.A) / 255
			dst.SetNRGBA(dx, dy, color.NRGBA{
				R: round8(float64(c.R)*a + float64(d.R)*(1-a)),
				G: round8(float64(c.G)*a + float64(d.G)*(1-a)),
				B: round8(float64(c.B)*a + float64(d.B)*(1-a)),
				A: 255,
			})
		}
	}
}
