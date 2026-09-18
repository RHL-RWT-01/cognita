package pdf

import (
	"bytes"
	"fmt"
	"math"

	"cognita/internal/primitive"
)

// matrix is a PDF transformation matrix [a b c d e f]:
//
//	x' = a·x + c·y + e
//	y' = b·x + d·y + f
type matrix [6]float64

func identity() matrix { return matrix{1, 0, 0, 1, 0, 0} }

// mul returns m × n (apply m first, then n).
func (m matrix) mul(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[1]*n[2],
		m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2],
		m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4],
		m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

func (m matrix) apply(x, y float64) (float64, float64) {
	return m[0]*x + m[2]*y + m[4], m[1]*x + m[3]*y + m[5]
}

func translation(tx, ty float64) matrix { return matrix{1, 0, 0, 1, tx, ty} }

// gstate is the graphics + text state the interpreter tracks.
type gstate struct {
	ctm         matrix
	fillColor   string
	strokeColor string
	font        *font
	fontName    string
	size        float64
	charSpacing float64
	wordSpacing float64
	horizScale  float64 // Tz / 100
	leading     float64
	rise        float64
	renderMode  int     // Tr: 2 = fill+stroke (faux bold), 3 = invisible
	lineWidth   float64 // w: stroke width in user space
}

// interpreter executes one page's content stream, collecting primitives.
type interpreter struct {
	doc   *document
	page  *page
	fonts map[string]*font

	gs    gstate
	stack []gstate
	// Text object state (valid between BT/ET).
	tm, tlm matrix

	frags  []primitive.Fragment
	images []primitive.Image
	// Decoration graphics collected from path painting.
	rules      []primitive.Rule
	vrules     []primitive.VRule
	highlights []primitive.Highlight
	// Current path being built (user-space rects and line segments), used to
	// recover text decorations and table rules.
	pathRects [][4]float64 // x, y, w, h
	pathSegs  [][4]float64 // x1, y1, x2, y2
	curX      float64
	curY      float64
	// Full current path, captured for vector-graphic recovery: subpaths of
	// user-space points with Béziers flattened. hasCurve/hasDiag mark it as
	// genuine art (not an axis-aligned rule/box).
	curSub   [][]primitive.Point
	hasCurve bool
	hasDiag  bool
	// paths accumulates recovered vector graphics for the page.
	paths []primitive.Path
	// formDepth guards against recursive form XObjects.
	formDepth int
	// mc is the marked-content stack (BDC/BMC ... EMC). Its top frame gives
	// the current MCID and artifact flag stamped onto emitted primitives, and
	// carries any /ActualText replacement in force. Independent of q/Q.
	mc []*mcFrame
}

const maxFormDepth = 12

// run interprets a page's full content and returns the interpreter holding
// the collected primitives (fragments, images, decoration graphics).
func (d *document) run(p *page) (*interpreter, error) {
	content, err := d.contents(p)
	if err != nil {
		return nil, err
	}
	in := &interpreter{
		doc:   d,
		page:  p,
		fonts: map[string]*font{},
		gs:    gstate{ctm: identity(), horizScale: 1},
	}
	if err := in.exec(content, p.resources); err != nil {
		return nil, err
	}
	return in, nil
}

// deviceXY converts a point already transformed by the CTM (PDF user space,
// bottom-left origin) into primitive space (top-left origin), applying the
// page /Rotate.
func (in *interpreter) deviceXY(x, y float64) (float64, float64) {
	mb := in.page.mediaBox
	switch in.page.rotate {
	case 90:
		return y - mb[1], x - mb[0]
	case 180:
		return mb[2] - x, y - mb[1]
	case 270:
		return mb[3] - y, mb[2] - x
	default:
		return x - mb[0], mb[3] - y
	}
}

// exec runs one content stream against a resource dictionary.
func (in *interpreter) exec(content []byte, resources Dict) error {
	l := newLexer(content)
	var operands []Object
	for {
		t, err := l.next()
		if err != nil {
			// Content streams from damaged files may contain junk; skip a
			// byte and resynchronize rather than losing the page.
			l.pos++
			l.peeked = nil
			operands = operands[:0]
			if l.pos >= len(content) {
				return nil
			}
			continue
		}
		if t.kind == tokEOF {
			return nil
		}
		if t.kind != tokKeyword {
			obj, err := l.parseObjectFrom(t)
			if err != nil {
				operands = operands[:0]
				continue
			}
			operands = append(operands, obj)
			if len(operands) > 64 {
				operands = operands[:0]
			}
			continue
		}
		op := string(t.val)
		switch op {
		case "true", "false", "null":
			obj, _ := l.parseObjectFrom(t)
			operands = append(operands, obj)
			continue
		case "BI":
			if err := skipInlineImage(l); err != nil {
				return nil // unrecoverable: inline image swallowed the rest
			}
		default:
			in.op(op, operands, resources)
		}
		operands = operands[:0]
	}
}

// op dispatches one content-stream operator.
func (in *interpreter) op(op string, args []Object, res Dict) {
	num := func(i int) float64 {
		if i < len(args) {
			if v, ok := toFloat(args[i]); ok {
				return v
			}
		}
		return 0
	}
	switch op {
	// --- graphics state ---
	case "q":
		in.stack = append(in.stack, in.gs)
	case "Q":
		if n := len(in.stack); n > 0 {
			in.gs = in.stack[n-1]
			in.stack = in.stack[:n-1]
		}
	case "cm":
		if len(args) >= 6 {
			m := matrix{num(0), num(1), num(2), num(3), num(4), num(5)}
			in.gs.ctm = m.mul(in.gs.ctm)
		}

	// --- color ---
	case "g":
		v := clamp01(num(0))
		in.gs.fillColor = rgbHex(v, v, v)
	case "rg":
		in.gs.fillColor = rgbHex(clamp01(num(0)), clamp01(num(1)), clamp01(num(2)))
	case "k":
		c, m, y, k := clamp01(num(0)), clamp01(num(1)), clamp01(num(2)), clamp01(num(3))
		in.gs.fillColor = rgbHex((1-c)*(1-k), (1-m)*(1-k), (1-y)*(1-k))
	case "sc", "scn":
		switch len(args) {
		case 1:
			v := clamp01(num(0))
			in.gs.fillColor = rgbHex(v, v, v)
		case 3:
			in.gs.fillColor = rgbHex(clamp01(num(0)), clamp01(num(1)), clamp01(num(2)))
		}
	case "G":
		v := clamp01(num(0))
		in.gs.strokeColor = rgbHex(v, v, v)
	case "RG":
		in.gs.strokeColor = rgbHex(clamp01(num(0)), clamp01(num(1)), clamp01(num(2)))
	case "K":
		c, m, y, k := clamp01(num(0)), clamp01(num(1)), clamp01(num(2)), clamp01(num(3))
		in.gs.strokeColor = rgbHex((1-c)*(1-k), (1-m)*(1-k), (1-y)*(1-k))
	case "SC", "SCN":
		switch len(args) {
		case 1:
			v := clamp01(num(0))
			in.gs.strokeColor = rgbHex(v, v, v)
		case 3:
			in.gs.strokeColor = rgbHex(clamp01(num(0)), clamp01(num(1)), clamp01(num(2)))
		}

	// --- path construction (tracked to recover text decorations, table rules
	// and vector graphics) ---
	case "w":
		in.gs.lineWidth = num(0)
	case "m":
		in.pathMoveTo(num(0), num(1))
	case "l":
		x, y := num(0), num(1)
		in.pathSegs = append(in.pathSegs, [4]float64{in.curX, in.curY, x, y})
		in.pathLineTo(x, y)
	case "c":
		if len(args) >= 6 {
			in.pathCurveTo(num(0), num(1), num(2), num(3), num(4), num(5))
		}
	case "v":
		if len(args) >= 4 {
			in.pathCurveTo(in.curX, in.curY, num(0), num(1), num(2), num(3))
		}
	case "y":
		if len(args) >= 4 {
			in.pathCurveTo(num(0), num(1), num(2), num(3), num(2), num(3))
		}
	case "re":
		if len(args) >= 4 {
			in.pathRects = append(in.pathRects, [4]float64{num(0), num(1), num(2), num(3)})
			in.pathRect(num(0), num(1), num(2), num(3))
		}
	case "h":
		in.pathClose()

	// --- path painting ---
	case "f", "F", "f*", "b", "b*", "B", "B*":
		in.paintPath(true, op == "b" || op == "b*" || op == "B" || op == "B*")
	case "S", "s":
		in.paintPath(false, true)
	case "n":
		in.clearPath()

	// --- text object ---
	case "BT":
		in.tm, in.tlm = identity(), identity()
	case "ET":
		// nothing to reset; tm is only read inside BT/ET
	case "Tf":
		if len(args) >= 2 {
			if n, ok := args[0].(Name); ok {
				in.gs.font = in.lookupFont(n, res)
				in.gs.fontName = string(n)
			}
			in.gs.size = num(1)
		}
	case "Td":
		in.tlm = translation(num(0), num(1)).mul(in.tlm)
		in.tm = in.tlm
	case "TD":
		in.gs.leading = -num(1)
		in.tlm = translation(num(0), num(1)).mul(in.tlm)
		in.tm = in.tlm
	case "Tm":
		if len(args) >= 6 {
			in.tlm = matrix{num(0), num(1), num(2), num(3), num(4), num(5)}
			in.tm = in.tlm
		}
	case "T*":
		in.tlm = translation(0, -in.gs.leading).mul(in.tlm)
		in.tm = in.tlm
	case "TL":
		in.gs.leading = num(0)
	case "Tc":
		in.gs.charSpacing = num(0)
	case "Tw":
		in.gs.wordSpacing = num(0)
	case "Tz":
		in.gs.horizScale = num(0) / 100
	case "Ts":
		in.gs.rise = num(0)
	case "Tr":
		in.gs.renderMode = int(num(0))

	// --- text showing ---
	case "Tj":
		if len(args) >= 1 {
			if s, ok := args[0].(String); ok {
				in.showText([]Object{s})
			}
		}
	case "'":
		in.tlm = translation(0, -in.gs.leading).mul(in.tlm)
		in.tm = in.tlm
		if len(args) >= 1 {
			if s, ok := args[0].(String); ok {
				in.showText([]Object{s})
			}
		}
	case "\"":
		if len(args) >= 3 {
			in.gs.wordSpacing = num(0)
			in.gs.charSpacing = num(1)
			in.tlm = translation(0, -in.gs.leading).mul(in.tlm)
			in.tm = in.tlm
			if s, ok := args[2].(String); ok {
				in.showText([]Object{s})
			}
		}
	case "TJ":
		if len(args) >= 1 {
			if arr, ok := args[0].(Array); ok {
				in.showText(arr)
			}
		}

	// --- XObjects ---
	case "Do":
		if len(args) >= 1 {
			if n, ok := args[0].(Name); ok {
				in.doXObject(n, res)
			}
		}

	// --- marked content (tagged PDF) ---
	case "BDC", "BMC":
		in.beginMarkedContent(op, args, res)
	case "EMC":
		in.endMarkedContent()
	}
}

// TJ kerning adjustments are in 1/1000 em. Gaps beyond wordGapEm are
// inter-word spacing the producer encoded as pen movement instead of a
// space glyph; gaps beyond cellGapEm are layout jumps (e.g. table cells
// typeset with one TJ array) that must become separate fragments so the
// layout engine sees their true geometry.
const (
	wordGapEm = 0.15
	cellGapEm = 1.2
)

// showText renders one show-text operation (the elements of a TJ array, or
// a single string) as primitive fragments, splitting at large kerning jumps
// and turning word-sized kerning gaps into spaces.
func (in *interpreter) showText(elems []Object) {
	f := in.gs.font
	if f == nil || in.gs.size == 0 {
		return
	}
	th := in.gs.horizScale
	if th == 0 {
		th = 1
	}

	var text bytes.Buffer
	// Track the device-space extent of the run.
	startX, startY := 0.0, 0.0
	started := false
	var endX, endY float64

	mark := func() (float64, float64) {
		// Baseline point of the current pen position, device space.
		trm := in.tm.mul(in.gs.ctm)
		ux, uy := trm.apply(0, in.gs.rise)
		return in.deviceXY(ux, uy)
	}

	flush := func() {
		if !started || text.Len() == 0 {
			started = false
			text.Reset()
			return
		}
		txt := text.String()
		started = false
		text.Reset()
		if isAllWhitespace(txt) {
			return
		}

		// Effective on-page font size: transform a unit vertical vector.
		trm := in.tm.mul(in.gs.ctm)
		effSize := in.gs.size * math.Hypot(trm[2], trm[3])
		if effSize == 0 {
			effSize = in.gs.size
		}

		// The baseline is taken at the pen start: under page rotation the
		// advance direction is vertical in device space, so endY tracks the
		// run's extent, not its baseline.
		x0, x1 := math.Min(startX, endX), math.Max(startX, endX)
		baseline := startY
		ascent := 0.8 * effSize
		height := math.Max(effSize, math.Abs(endY-startY))
		in.emit(primitive.Fragment{
			Text:     txt,
			X:        x0,
			Y:        math.Min(startY, endY) - ascent,
			Width:    x1 - x0,
			Height:   height,
			Baseline: baseline,
			FontName: fontDisplayName(in.gs.font, in.gs.fontName),
			FontRef:  in.gs.font.embeddedRef(),
			FontSize: effSize,
			// Render mode 2 (fill + stroke) is the classic faux-bold.
			Bold:   in.gs.font.bold || in.gs.renderMode == 2,
			Italic: in.gs.font.italic,
			Color:  in.gs.fillColor,
		})
	}

	for _, el := range elems {
		switch v := el.(type) {
		case int64, float64:
			adj, _ := toFloat(v)
			gapEm := -adj / 1000
			if gapEm > cellGapEm {
				flush()
			} else if gapEm > wordGapEm && text.Len() > 0 && !bytes.HasSuffix(text.Bytes(), []byte(" ")) {
				text.WriteByte(' ')
			}
			tx := -adj / 1000 * in.gs.size * th
			in.tm = translation(tx, 0).mul(in.tm)
		case String:
			runs := f.decode(v)
			codes := codesOf(f, v)
			for i, r := range runs {
				if !started {
					startX, startY = mark()
					started = true
				}
				text.WriteString(r.text)
				w0 := r.width / 1000
				tx := (w0*in.gs.size + in.gs.charSpacing) * th
				if i < len(codes) && f.isWordSpace(codes[i]) {
					tx += in.gs.wordSpacing * th
				}
				in.tm = translation(tx, 0).mul(in.tm)
				endX, endY = mark()
			}
		}
	}
	flush()
}

// paintPath classifies the pending path as text-decoration graphics and
// clears it. Thin filled bars and horizontal stroked lines become Rules
// (underline/strikethrough/border candidates); larger light-colored fills
// become Highlights. Everything else is ignored - Cognita does not render
// vector art.
func (in *interpreter) paintPath(fill, stroke bool) {
	for _, r := range in.pathRects {
		x0, y0, x1, y1 := in.deviceRect(r[0], r[1], r[2], r[3])
		w, h := x1-x0, y1-y0
		switch {
		case fill && h <= 3 && w >= 4:
			in.rules = append(in.rules, primitive.Rule{X: x0, Y: y0, W: w, H: h, Color: in.gs.fillColor})
		case fill && w <= 3 && h >= 4:
			in.vrules = append(in.vrules, primitive.VRule{X: x0, Y: y0, W: w, H: h, Color: in.gs.fillColor})
		case fill && w >= 6 && h >= 5 && isHighlightColor(in.gs.fillColor):
			in.highlights = append(in.highlights, primitive.Highlight{X: x0, Y: y0, W: w, H: h, Color: in.gs.fillColor})
		}
	}
	if stroke {
		// Stroked rectangles are table cell borders: decompose each into its
		// four axis-aligned edges so grid lines reach table detection.
		for _, r := range in.pathRects {
			in.emitRectGrid(r)
		}
		for _, s := range in.pathSegs {
			ux0, uy0 := in.gs.ctm.apply(s[0], s[1])
			ux1, uy1 := in.gs.ctm.apply(s[2], s[3])
			dx0, dy0 := in.deviceXY(ux0, uy0)
			dx1, dy1 := in.deviceXY(ux1, uy1)
			switch {
			case math.Abs(dy1-dy0) <= 2 && math.Abs(dx1-dx0) >= 4:
				x0, x1 := math.Min(dx0, dx1), math.Max(dx0, dx1)
				y := (dy0 + dy1) / 2
				in.rules = append(in.rules, primitive.Rule{X: x0, Y: y - 0.5, W: x1 - x0, H: 1, Color: in.gs.strokeColor})
			case math.Abs(dx1-dx0) <= 2 && math.Abs(dy1-dy0) >= 4:
				y0, y1 := math.Min(dy0, dy1), math.Max(dy0, dy1)
				x := (dx0 + dx1) / 2
				in.vrules = append(in.vrules, primitive.VRule{X: x - 0.5, Y: y0, W: 1, H: y1 - y0, Color: in.gs.strokeColor})
			}
		}
	}
	in.captureVector(fill, stroke)
	in.clearPath()
}

// deviceRect transforms a user-space rectangle into a device-space
// axis-aligned bounding box (x0, y0, x1, y1 with y0 <= y1).
func (in *interpreter) deviceRect(x, y, w, h float64) (float64, float64, float64, float64) {
	corners := [4][2]float64{{x, y}, {x + w, y}, {x, y + h}, {x + w, y + h}}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, c := range corners {
		ux, uy := in.gs.ctm.apply(c[0], c[1])
		dx, dy := in.deviceXY(ux, uy)
		minX, maxX = math.Min(minX, dx), math.Max(maxX, dx)
		minY, maxY = math.Min(minY, dy), math.Max(maxY, dy)
	}
	return minX, minY, maxX, maxY
}

// isHighlightColor reports whether a "#rrggbb" color reads as a marker
// highlight: light enough to sit behind text and visibly saturated (grays,
// near-white and near-black fills are backgrounds or dividers).
func isHighlightColor(hex string) bool {
	if len(hex) != 7 || hex[0] != '#' {
		return false
	}
	var r, g, b int
	if _, err := fmt.Sscanf(hex[1:], "%02x%02x%02x", &r, &g, &b); err != nil {
		return false
	}
	max := r
	if g > max {
		max = g
	}
	if b > max {
		max = b
	}
	min := r
	if g < min {
		min = g
	}
	if b < min {
		min = b
	}
	return max-min >= 38 && (r+g+b)/3 >= 115
}

// codesOf returns the character codes of a show string, aligned with the
// runs produced by font.decode.
func codesOf(f *font, s String) []int {
	if f.type0 {
		out := make([]int, 0, len(s)/2)
		for i := 0; i+1 < len(s); i += 2 {
			out = append(out, int(s[i])<<8|int(s[i+1]))
		}
		return out
	}
	out := make([]int, len(s))
	for i, b := range s {
		out[i] = int(b)
	}
	return out
}

func (in *interpreter) lookupFont(name Name, res Dict) *font {
	key := string(name)
	if f, ok := in.fonts[key]; ok {
		return f
	}
	var f *font
	if res != nil {
		if fonts, ok := res.dict(in.doc, "Font"); ok {
			if fd, ok := fonts.dict(in.doc, name); ok {
				f = in.doc.loadFont(fd)
			}
		}
	}
	if f == nil {
		f = &font{name: string(name), defaultWidth: 500, widths: map[int]float64{}, encoding: &standard}
	}
	in.fonts[key] = f
	return f
}

// doXObject executes a form XObject or records an image placement.
func (in *interpreter) doXObject(name Name, res Dict) {
	if res == nil {
		return
	}
	xobjs, ok := res.dict(in.doc, "XObject")
	if !ok {
		return
	}
	stm, ok := xobjs.stream(in.doc, name)
	if !ok {
		return
	}
	subtype, _ := stm.Dict.name(in.doc, "Subtype")
	switch subtype {
	case "Image":
		in.placeImage(string(name), stm)
	case "Form":
		if in.formDepth >= maxFormDepth {
			return
		}
		data, err := in.doc.decodeStream(stm)
		if err != nil {
			return
		}
		formRes, ok := stm.Dict.dict(in.doc, "Resources")
		if !ok {
			formRes = res
		}
		saved := in.gs
		savedFonts := in.fonts
		in.fonts = map[string]*font{} // form resources shadow page fonts
		if mArr, ok := stm.Dict.array(in.doc, "Matrix"); ok && len(mArr) == 6 {
			var m matrix
			for i := 0; i < 6; i++ {
				m[i], _ = toFloat(in.doc.resolve(mArr[i]))
			}
			in.gs.ctm = m.mul(in.gs.ctm)
		}
		in.formDepth++
		in.exec(data, formRes) //nolint:errcheck // best effort
		in.formDepth--
		in.gs = saved
		in.fonts = savedFonts
	}
}

// placeImage records an image XObject's placement; pixel data extraction
// happens in images.go.
func (in *interpreter) placeImage(name string, stm *Stream) {
	// The image occupies the unit square transformed by the CTM.
	corners := [4][2]float64{{0, 0}, {1, 0}, {0, 1}, {1, 1}}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, c := range corners {
		ux, uy := in.gs.ctm.apply(c[0], c[1])
		dx, dy := in.deviceXY(ux, uy)
		minX, maxX = math.Min(minX, dx), math.Max(maxX, dx)
		minY, maxY = math.Min(minY, dy), math.Max(maxY, dy)
	}
	img := in.doc.extractImage(name, stm)
	img.X, img.Y = minX, minY
	img.Width, img.Height = maxX-minX, maxY-minY
	img.MCID = in.curMCID()
	img.Artifact = in.curArtifact()
	in.images = append(in.images, img)
}

// skipInlineImage consumes a BI ... ID <binary> EI sequence.
func skipInlineImage(l *lexer) error {
	// Skip dict tokens until ID.
	for {
		t, err := l.next()
		if err != nil {
			return err
		}
		if t.kind == tokEOF {
			return fmt.Errorf("pdf: unterminated inline image")
		}
		if t.keyword("ID") {
			break
		}
	}
	// Binary data follows one whitespace byte; scan for a whitespace-EI.
	data := l.data
	i := l.pos + 1
	for i < len(data)-1 {
		if data[i] == 'E' && data[i+1] == 'I' &&
			(i == 0 || isWhitespace(data[i-1])) &&
			(i+2 >= len(data) || isWhitespace(data[i+2]) || isDelimiter(data[i+2])) {
			l.pos = i + 2
			l.peeked = nil
			return nil
		}
		i++
	}
	return fmt.Errorf("pdf: unterminated inline image data")
}

func rgbHex(r, g, b float64) string {
	return fmt.Sprintf("#%02x%02x%02x", int(r*255+0.5), int(g*255+0.5), int(b*255+0.5))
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

func fontDisplayName(f *font, resourceName string) string {
	if f != nil && f.name != "" {
		return f.name
	}
	return resourceName
}

func isAllWhitespace(s string) bool {
	for _, r := range s {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' && r != ' ' {
			return false
		}
	}
	return true
}
