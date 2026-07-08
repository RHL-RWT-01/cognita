package email

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"strings"

	"github.com/cognita/cognita/internal/ir"
	htmlparser "github.com/cognita/cognita/internal/parser/html"
)

// maxParts bounds MIME recursion so a pathological message cannot exhaust
// memory or the stack.
const maxParts = 512

// bodyBuilder accumulates blocks while walking a MIME tree.
type bodyBuilder struct {
	blocks     []*ir.Block
	partBudget int
}

// parseBody decodes a message body of the given content type into blocks.
func parseBody(contentType, encoding string, r io.Reader) ([]*ir.Block, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	b := &bodyBuilder{partBudget: maxParts}
	b.walk(contentType, encoding, "", raw)
	return b.blocks, nil
}

// walk processes one MIME entity, recursing into multipart containers.
func (b *bodyBuilder) walk(contentType, encoding, disposition string, raw []byte) {
	if b.partBudget <= 0 {
		return
	}
	b.partBudget--

	mediaType, params := parseMediaType(contentType)
	if strings.HasPrefix(mediaType, "multipart/") {
		b.walkMultipart(mediaType, params["boundary"], raw)
		return
	}

	decoded := decodeTransfer(encoding, raw)
	_, dispParams := parseMediaType(disposition)
	filename := decodeHeaderParam(firstNonEmpty(dispParams["filename"], params["name"]))

	switch {
	case isAttachment(disposition, filename, mediaType):
		b.attachment(filename, mediaType, decoded)
	case mediaType == "text/html":
		b.htmlBody(decoded, params["charset"])
	case mediaType == "text/plain", mediaType == "":
		b.plainBody(decoded, params["charset"])
	default:
		// Unknown inline type with content: treat as an attachment.
		if len(decoded) > 0 {
			b.attachment(filename, mediaType, decoded)
		}
	}
}

// walkMultipart handles multipart/* containers. For multipart/alternative
// only the richest representation is kept; other containers process every
// part in order.
func (b *bodyBuilder) walkMultipart(mediaType, boundary string, raw []byte) {
	if boundary == "" {
		return
	}
	mr := multipart.NewReader(strings.NewReader(string(raw)), boundary)
	var parts []part
	for {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(p)
		parts = append(parts, part{
			contentType: p.Header.Get("Content-Type"),
			encoding:    p.Header.Get("Content-Transfer-Encoding"),
			disposition: p.Header.Get("Content-Disposition"),
			data:        data,
		})
	}

	if mediaType == "multipart/alternative" {
		if best := richestPart(parts); best != nil {
			b.walk(best.contentType, best.encoding, best.disposition, best.data)
		}
		return
	}
	for _, p := range parts {
		b.walk(p.contentType, p.encoding, p.disposition, p.data)
	}
}

type part struct {
	contentType, encoding, disposition string
	data                               []byte
}

// richestPart prefers HTML, then plain text, then the first part.
func richestPart(parts []part) *part {
	var plain, html *part
	for i := range parts {
		mt, _ := parseMediaType(parts[i].contentType)
		switch mt {
		case "text/html":
			if html == nil {
				html = &parts[i]
			}
		case "text/plain":
			if plain == nil {
				plain = &parts[i]
			}
		}
	}
	switch {
	case html != nil:
		return html
	case plain != nil:
		return plain
	case len(parts) > 0:
		return &parts[0]
	}
	return nil
}

// plainBody splits plain text into paragraphs on blank lines.
func (b *bodyBuilder) plainBody(data []byte, charset string) {
	text := decodeCharset(data, charset)
	for _, para := range splitParagraphs(text) {
		b.blocks = append(b.blocks, &ir.Block{
			Type: ir.Paragraph, Text: para, Spans: []ir.Span{{Text: para}},
		})
	}
}

// htmlBody structures an HTML body through the HTML parser and appends its
// blocks. On failure it falls back to plain-text handling.
func (b *bodyBuilder) htmlBody(data []byte, charset string) {
	res, err := htmlparser.New().Parse(context.Background(), []byte(decodeCharset(data, charset)))
	if err != nil || res.Document == nil || len(res.Document.Pages) == 0 {
		b.plainBody(data, charset)
		return
	}
	b.blocks = append(b.blocks, res.Document.Pages[0].Blocks...)
}

// attachment records an attachment: images become image blocks; others are
// noted as captions carrying name, type and size.
func (b *bodyBuilder) attachment(filename, mediaType string, data []byte) {
	if filename == "" {
		filename = "attachment"
	}
	if strings.HasPrefix(mediaType, "image/") && len(data) > 0 {
		b.blocks = append(b.blocks, &ir.Block{Type: ir.Image, ImageData: &ir.ImageData{
			Name: filename, MIME: mediaType, AltText: filename, Data: data,
		}})
		return
	}
	note := fmt.Sprintf("Attachment: %s (%s, %d bytes)", filename, orUnknown(mediaType), len(data))
	b.blocks = append(b.blocks, &ir.Block{Type: ir.Caption, Text: note, Spans: []ir.Span{{Text: note}}})
}

// --- decoding helpers -----------------------------------------------------------

func parseMediaType(ct string) (string, map[string]string) {
	if ct == "" {
		return "", map[string]string{}
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		mt, _, _ = strings.Cut(ct, ";")
		return strings.ToLower(strings.TrimSpace(mt)), map[string]string{}
	}
	return mt, params
}

func decodeTransfer(encoding string, raw []byte) []byte {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		clean := strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
				return -1
			}
			return r
		}, string(raw))
		if dec, err := base64.StdEncoding.DecodeString(clean); err == nil {
			return dec
		}
		return raw
	case "quoted-printable":
		if dec, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(string(raw)))); err == nil {
			return dec
		}
		return raw
	default:
		return raw
	}
}

// decodeCharset converts part bytes to a UTF-8 string. UTF-8 and US-ASCII
// pass through; ISO-8859-1 / Latin-1 is decoded byte-for-rune. Other
// charsets are returned as-is.
func decodeCharset(data []byte, charset string) string {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "", "utf-8", "utf8", "us-ascii", "ascii":
		return string(data)
	case "iso-8859-1", "latin1", "latin-1", "windows-1252", "cp1252":
		var sb strings.Builder
		sb.Grow(len(data))
		for _, c := range data {
			sb.WriteRune(rune(c))
		}
		return sb.String()
	default:
		return string(data)
	}
}

func decodeHeaderParam(v string) string {
	if v == "" {
		return ""
	}
	if decoded, err := (&mime.WordDecoder{}).DecodeHeader(v); err == nil {
		return decoded
	}
	return v
}

// isAttachment reports whether a part should be treated as an attachment
// rather than inline body text.
func isAttachment(disposition, filename, mediaType string) bool {
	disp, _ := parseMediaType(disposition)
	if disp == "attachment" {
		return true
	}
	if filename != "" && mediaType != "text/plain" && mediaType != "text/html" {
		return true
	}
	return false
}

func splitParagraphs(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var out []string
	for _, block := range strings.Split(text, "\n\n") {
		if p := strings.TrimSpace(block); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func orUnknown(s string) string {
	if s == "" {
		return "application/octet-stream"
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
