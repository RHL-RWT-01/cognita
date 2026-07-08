package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
)

// ErrEncrypted is returned for password-protected files.
var ErrEncrypted = errors.New("pdf: encrypted PDFs are not supported")

// xrefEntry locates one object: either a byte offset in the file (classic)
// or a position inside an object stream (compressed).
type xrefEntry struct {
	offset     int64
	stmNum     int // object stream containing the object
	stmIdx     int // index within that stream
	compressed bool
}

// document is a parsed PDF file: xref, trailer, and lazy object loading.
type document struct {
	data    []byte
	xref    map[int]xrefEntry
	trailer Dict
	cache   map[int]Object
	// objStms caches decoded object streams by stream object number.
	objStms map[int]map[int]Object
}

// newDocument locates the xref, loads the trailer chain and validates that
// the file is readable. On a broken xref it falls back to scanning the
// whole file for object headers.
func newDocument(data []byte) (*document, error) {
	d := &document{
		data:    data,
		xref:    map[int]xrefEntry{},
		trailer: Dict{},
		cache:   map[int]Object{},
		objStms: map[int]map[int]Object{},
	}
	if err := d.loadXref(); err != nil || d.trailer["Root"] == nil {
		if scanErr := d.recoverByScan(); scanErr != nil {
			if err == nil {
				err = scanErr
			}
			return nil, fmt.Errorf("pdf: unreadable cross-reference data: %w", err)
		}
	}
	if enc := d.trailer["Encrypt"]; enc != nil {
		return nil, ErrEncrypted
	}
	return d, nil
}

// --- resolution ------------------------------------------------------------

// resolve follows indirect references (bounded, cycle-safe).
func (d *document) resolve(o Object) Object {
	for i := 0; i < 32; i++ {
		ref, ok := o.(Ref)
		if !ok {
			return o
		}
		o = d.object(ref.Num)
	}
	return nil
}

// object loads (and caches) the object with the given number.
func (d *document) object(num int) Object {
	if o, ok := d.cache[num]; ok {
		return o
	}
	e, ok := d.xref[num]
	if !ok {
		return nil
	}
	var obj Object
	if e.compressed {
		obj = d.objectFromStream(e.stmNum, num)
	} else {
		o, _, err := d.parseIndirectAt(e.offset)
		if err == nil {
			obj = o
		}
	}
	d.cache[num] = obj
	return obj
}

// parseIndirectAt parses "N G obj ... endobj" at a byte offset, returning
// the contained object and its number.
func (d *document) parseIndirectAt(offset int64) (Object, int, error) {
	if offset < 0 || offset >= int64(len(d.data)) {
		return nil, 0, fmt.Errorf("pdf: object offset %d out of range", offset)
	}
	l := newLexer(d.data)
	l.pos = int(offset)
	numTok, err := l.next()
	if err != nil || numTok.kind != tokInteger {
		return nil, 0, fmt.Errorf("pdf: expected object number at offset %d", offset)
	}
	genTok, err := l.next()
	if err != nil || genTok.kind != tokInteger {
		return nil, 0, fmt.Errorf("pdf: expected generation number at offset %d", offset)
	}
	kw, err := l.next()
	if err != nil || !kw.keyword("obj") {
		return nil, 0, fmt.Errorf("pdf: expected 'obj' at offset %d", offset)
	}
	obj, err := l.parseObject()
	if err != nil {
		return nil, 0, err
	}
	// Stream?
	nt, err := l.peek(0)
	if err == nil && nt.keyword("stream") {
		l.next()
		dict, ok := obj.(Dict)
		if !ok {
			return nil, 0, fmt.Errorf("pdf: stream without dictionary at offset %d", offset)
		}
		raw, err := d.streamData(dict, l)
		if err != nil {
			return nil, 0, err
		}
		obj = &Stream{Dict: dict, Raw: raw}
	}
	return obj, int(numTok.i), nil
}

// streamData slices the raw stream bytes following a "stream" keyword. The
// declared /Length is used when sane; otherwise the data runs to the next
// "endstream".
func (d *document) streamData(dict Dict, l *lexer) ([]byte, error) {
	// After "stream": CRLF or LF (a lone CR is tolerated).
	pos := l.pos
	if pos < len(d.data) && d.data[pos] == '\r' {
		pos++
	}
	if pos < len(d.data) && d.data[pos] == '\n' {
		pos++
	}
	length, ok := dict.int(d, "Length")
	if ok && length >= 0 && pos+int(length) <= len(d.data) {
		end := pos + int(length)
		// Sanity: "endstream" should follow (possibly after EOL).
		probe := d.data[end:min(end+20, len(d.data))]
		if bytes.Contains(probe, []byte("endstream")) {
			return d.data[pos:end], nil
		}
	}
	// Recover by scanning for endstream.
	idx := bytes.Index(d.data[pos:], []byte("endstream"))
	if idx < 0 {
		return nil, fmt.Errorf("pdf: unterminated stream at offset %d", pos)
	}
	end := pos + idx
	// Trim the EOL that precedes endstream.
	for end > pos && (d.data[end-1] == '\n' || d.data[end-1] == '\r') {
		end--
	}
	return d.data[pos:end], nil
}

// objectFromStream extracts object objNum from object stream stmNum.
func (d *document) objectFromStream(stmNum, objNum int) Object {
	objs, ok := d.objStms[stmNum]
	if !ok {
		objs = d.decodeObjStm(stmNum)
		d.objStms[stmNum] = objs
	}
	return objs[objNum]
}

func (d *document) decodeObjStm(stmNum int) map[int]Object {
	out := map[int]Object{}
	e, ok := d.xref[stmNum]
	if !ok || e.compressed {
		return out
	}
	o, _, err := d.parseIndirectAt(e.offset)
	if err != nil {
		return out
	}
	stm, ok := o.(*Stream)
	if !ok {
		return out
	}
	data, err := d.decodeStream(stm)
	if err != nil {
		return out
	}
	n, _ := stm.Dict.int(d, "N")
	first, _ := stm.Dict.int(d, "First")
	header := newLexer(data)
	type pair struct{ num, off int }
	pairs := make([]pair, 0, n)
	for i := int64(0); i < n; i++ {
		numTok, err1 := header.next()
		offTok, err2 := header.next()
		if err1 != nil || err2 != nil || numTok.kind != tokInteger || offTok.kind != tokInteger {
			break
		}
		pairs = append(pairs, pair{int(numTok.i), int(offTok.i)})
	}
	for _, p := range pairs {
		start := int(first) + p.off
		if start < 0 || start >= len(data) {
			continue
		}
		ol := newLexer(data)
		ol.pos = start
		obj, err := ol.parseObject()
		if err == nil {
			out[p.num] = obj
		}
	}
	return out
}

// --- xref loading -------------------------------------------------------------

func (d *document) loadXref() error {
	start, err := d.findStartXref()
	if err != nil {
		return err
	}
	seen := map[int64]bool{}
	for start >= 0 && !seen[start] {
		seen[start] = true
		next, err := d.loadXrefSection(start)
		if err != nil {
			return err
		}
		start = next
	}
	return nil
}

// findStartXref locates the startxref value near EOF.
func (d *document) findStartXref() (int64, error) {
	tail := d.data
	if len(tail) > 2048 {
		tail = tail[len(tail)-2048:]
	}
	idx := bytes.LastIndex(tail, []byte("startxref"))
	if idx < 0 {
		return 0, fmt.Errorf("pdf: startxref not found")
	}
	l := newLexer(tail)
	l.pos = idx + len("startxref")
	t, err := l.next()
	if err != nil || t.kind != tokInteger {
		return 0, fmt.Errorf("pdf: bad startxref value")
	}
	return t.i, nil
}

// loadXrefSection parses one xref section (classic table or xref stream) at
// the given offset and returns the /Prev offset or -1.
func (d *document) loadXrefSection(offset int64) (int64, error) {
	if offset < 0 || offset >= int64(len(d.data)) {
		return -1, fmt.Errorf("pdf: xref offset %d out of range", offset)
	}
	l := newLexer(d.data)
	l.pos = int(offset)
	t, err := l.peek(0)
	if err != nil {
		return -1, err
	}
	if t.keyword("xref") {
		return d.loadClassicXref(l)
	}
	return d.loadXrefStream(offset)
}

func (d *document) loadClassicXref(l *lexer) (int64, error) {
	l.next() // consume "xref"
	for {
		t, err := l.peek(0)
		if err != nil {
			return -1, err
		}
		if t.keyword("trailer") {
			l.next()
			obj, err := l.parseObject()
			if err != nil {
				return -1, err
			}
			tr, ok := obj.(Dict)
			if !ok {
				return -1, fmt.Errorf("pdf: trailer is %s, want dict", objType(obj))
			}
			d.mergeTrailer(tr)
			// Hybrid files: an /XRefStm supplements the classic table.
			if x, ok := tr.int(nopResolver{}, "XRefStm"); ok {
				d.loadXrefStream(x) //nolint:errcheck // supplemental
			}
			if prev, ok := tr.int(nopResolver{}, "Prev"); ok {
				return prev, nil
			}
			return -1, nil
		}
		if t.kind != tokInteger {
			return -1, fmt.Errorf("pdf: malformed xref subsection at offset %d", t.pos)
		}
		startTok, _ := l.next()
		countTok, err := l.next()
		if err != nil || countTok.kind != tokInteger {
			return -1, fmt.Errorf("pdf: malformed xref subsection header")
		}
		// Entries are fixed 20-byte records; parse them positionally.
		l.skipWS()
		for i := int64(0); i < countTok.i; i++ {
			if l.pos+18 > len(d.data) {
				return -1, fmt.Errorf("pdf: truncated xref table")
			}
			rec := d.data[l.pos : l.pos+18]
			off, err1 := strconv.ParseInt(string(bytes.TrimSpace(rec[0:10])), 10, 64)
			typ := rec[17]
			if err1 == nil && typ == 'n' {
				num := int(startTok.i + i)
				if _, exists := d.xref[num]; !exists {
					d.xref[num] = xrefEntry{offset: off}
				}
			}
			l.pos += 18
			for l.pos < len(d.data) && isWhitespace(d.data[l.pos]) {
				l.pos++
			}
		}
	}
}

func (d *document) loadXrefStream(offset int64) (int64, error) {
	obj, _, err := d.parseIndirectAt(offset)
	if err != nil {
		return -1, err
	}
	stm, ok := obj.(*Stream)
	if !ok {
		return -1, fmt.Errorf("pdf: xref at %d is %s, want stream", offset, objType(obj))
	}
	data, err := d.decodeStream(stm)
	if err != nil {
		return -1, err
	}
	wArr, ok := stm.Dict.array(nopResolver{}, "W")
	if !ok || len(wArr) < 3 {
		return -1, fmt.Errorf("pdf: xref stream missing /W")
	}
	var w [3]int
	for i := 0; i < 3; i++ {
		v, ok := toInt(wArr[i])
		if !ok || v < 0 || v > 8 {
			return -1, fmt.Errorf("pdf: bad /W entry")
		}
		w[i] = int(v)
	}
	rowLen := w[0] + w[1] + w[2]
	if rowLen == 0 {
		return -1, fmt.Errorf("pdf: zero-width xref stream rows")
	}

	size, _ := stm.Dict.int(nopResolver{}, "Size")
	index, ok := stm.Dict.array(nopResolver{}, "Index")
	if !ok {
		index = Array{int64(0), size}
	}

	pos := 0
	readField := func(width int, def int64) int64 {
		if width == 0 {
			return def
		}
		v := int64(0)
		for k := 0; k < width && pos < len(data); k++ {
			v = v<<8 | int64(data[pos])
			pos++
		}
		return v
	}
	for i := 0; i+1 < len(index); i += 2 {
		start, _ := toInt(index[i])
		count, _ := toInt(index[i+1])
		for j := int64(0); j < count; j++ {
			if pos+rowLen > len(data) {
				break
			}
			typ := readField(w[0], 1)
			f2 := readField(w[1], 0)
			f3 := readField(w[2], 0)
			num := int(start + j)
			if _, exists := d.xref[num]; exists {
				continue
			}
			switch typ {
			case 1:
				d.xref[num] = xrefEntry{offset: f2}
			case 2:
				d.xref[num] = xrefEntry{compressed: true, stmNum: int(f2), stmIdx: int(f3)}
			}
		}
	}
	d.mergeTrailer(stm.Dict)
	if prev, ok := stm.Dict.int(nopResolver{}, "Prev"); ok {
		return prev, nil
	}
	return -1, nil
}

// mergeTrailer keeps the newest value for each trailer key.
func (d *document) mergeTrailer(tr Dict) {
	for k, v := range tr {
		if _, exists := d.trailer[k]; !exists {
			d.trailer[k] = v
		}
	}
}

// --- recovery -------------------------------------------------------------

var objHeaderRe = []byte(" obj")

// recoverByScan rebuilds the xref by scanning the file for "N G obj"
// headers. Later definitions win (incremental updates append).
func (d *document) recoverByScan() error {
	d.xref = map[int]xrefEntry{}
	data := d.data
	i := 0
	for {
		idx := bytes.Index(data[i:], objHeaderRe)
		if idx < 0 {
			break
		}
		end := i + idx // points at the space in " obj"
		i = end + len(objHeaderRe)
		// Walk backwards over "N G".
		genStart, genEnd := backInt(data, end)
		if genStart < 0 {
			continue
		}
		j := skipBackWS(data, genStart)
		numStart, numEnd := backInt(data, j)
		if numStart < 0 {
			continue
		}
		num, err1 := strconv.Atoi(string(data[numStart:numEnd]))
		_, err2 := strconv.Atoi(string(data[genStart:genEnd]))
		if err1 == nil && err2 == nil {
			d.xref[num] = xrefEntry{offset: int64(numStart)} // later wins
		}
	}
	if len(d.xref) == 0 {
		return fmt.Errorf("no object headers found")
	}
	// Find a trailer dict for /Root; else scan objects for the catalog.
	if idx := bytes.LastIndex(data, []byte("trailer")); idx >= 0 {
		l := newLexer(data)
		l.pos = idx + len("trailer")
		if obj, err := l.parseObject(); err == nil {
			if tr, ok := obj.(Dict); ok {
				d.mergeTrailer(tr)
			}
		}
	}
	if d.trailer["Root"] == nil {
		for num := range d.xref {
			if dict, ok := d.resolve(d.object(num)).(Dict); ok {
				if t, _ := dict.name(d, "Type"); t == "Catalog" {
					d.trailer["Root"] = Ref{Num: num}
					break
				}
			}
		}
	}
	if d.trailer["Root"] == nil {
		return fmt.Errorf("no document catalog found")
	}
	return nil
}

// backInt walks backwards from position j (exclusive) over one integer,
// returning its [start,end) or start=-1.
func backInt(data []byte, j int) (int, int) {
	end := j
	for end > 0 && data[end-1] >= '0' && data[end-1] <= '9' {
		end--
	}
	if end == j {
		return -1, -1
	}
	return end, j
}

func skipBackWS(data []byte, j int) int {
	for j > 0 && isWhitespace(data[j-1]) {
		j--
	}
	return j
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
