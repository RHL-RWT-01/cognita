// Package email implements Cognita's RFC 5322 message (.eml) parser.
//
// It reads the message with the standard library (net/mail, mime,
// mime/multipart), decoding transfer encodings and MIME structure, and
// converts the subject, envelope and body into the IR. HTML bodies are
// structured through internal/parser/html; image attachments become image
// blocks. Attachments are surfaced but not recursively parsed, which keeps
// the parser free of a dependency on the document manager.
package email

import (
	"context"
	"fmt"
	"mime"
	"net/mail"
	"strings"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser"
)

// Parser converts .eml bytes into the IR. It is stateless and safe for
// concurrent use.
type Parser struct{}

// New returns an email parser.
func New() parser.Parser { return &Parser{} }

// Format returns ir.FormatEmail.
func (*Parser) Format() ir.Format { return ir.FormatEmail }

// Parse reads an RFC 5322 message and converts it into a single-page IR.
func (*Parser) Parse(ctx context.Context, data []byte) (*parser.Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("email: %w", err)
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(data)))
	if err != nil {
		return nil, fmt.Errorf("email: parse message: %w", err)
	}

	dec := &mime.WordDecoder{}
	subject := decodeHeader(dec, msg.Header.Get("Subject"))
	from := decodeHeader(dec, msg.Header.Get("From"))

	var blocks []*ir.Block
	if subject != "" {
		blocks = append(blocks, heading(subject))
	}
	if env := envelopeBlock(dec, msg.Header); env != nil {
		blocks = append(blocks, env)
	}

	body, err := parseBody(msg.Header.Get("Content-Type"), msg.Header.Get("Content-Transfer-Encoding"), msg.Body)
	if err != nil {
		return nil, fmt.Errorf("email: %w", err)
	}
	blocks = append(blocks, body...)

	if len(blocks) == 0 {
		blocks = []*ir.Block{{Type: ir.Paragraph}}
	}

	doc := &ir.Document{
		SourceFormat: ir.FormatEmail,
		Metadata:     messageMetadata(dec, msg.Header, subject, from),
		Pages:        []*ir.Page{{Number: 1, Blocks: blocks}},
	}
	doc.AssignIDs()
	return &parser.Result{Document: doc}, nil
}

func heading(text string) *ir.Block {
	return &ir.Block{Type: ir.Heading, Level: 1, Text: text, Spans: []ir.Span{{Text: text}}}
}

// envelopeBlock builds a compact From/To/Date paragraph so the message
// context is retrievable alongside the body.
func envelopeBlock(dec *mime.WordDecoder, h mail.Header) *ir.Block {
	var lines []string
	for _, field := range []string{"From", "To", "Cc", "Date"} {
		if v := decodeHeader(dec, h.Get(field)); v != "" {
			lines = append(lines, field+": "+v)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	text := strings.Join(lines, "\n")
	return &ir.Block{Type: ir.Paragraph, Text: text, Spans: []ir.Span{{Text: text}}}
}

func messageMetadata(dec *mime.WordDecoder, h mail.Header, subject, from string) ir.Metadata {
	md := ir.Metadata{Title: subject, Author: from, PageCount: 1}
	if t, err := mail.ParseDate(h.Get("Date")); err == nil {
		u := t.UTC()
		md.CreatedAt = &u
	}
	custom := map[string]any{}
	for _, field := range []string{"To", "Cc", "Message-ID"} {
		if v := decodeHeader(dec, h.Get(field)); v != "" {
			custom[strings.ToLower(field)] = v
		}
	}
	if len(custom) > 0 {
		md.Custom = custom
	}
	return md
}

// decodeHeader decodes RFC 2047 encoded-words, falling back to the raw
// value when decoding fails.
func decodeHeader(dec *mime.WordDecoder, v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if decoded, err := dec.DecodeHeader(v); err == nil {
		return decoded
	}
	return v
}
