package email

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func parse(t *testing.T, raw string) *ir.Document {
	t.Helper()
	res, err := New().Parse(context.Background(), []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return res.Document
}

func blockText(bs []*ir.Block) string {
	var parts []string
	for _, b := range bs {
		parts = append(parts, string(b.Type)+":"+b.Text)
	}
	return strings.Join(parts, "|")
}

func TestPlainMessage(t *testing.T) {
	doc := parse(t, "From: Alice <alice@example.com>\r\n"+
		"To: bob@example.com\r\n"+
		"Subject: Quarterly update\r\n"+
		"Date: Mon, 02 Jan 2023 15:04:05 +0000\r\n"+
		"Content-Type: text/plain; charset=utf-8\r\n"+
		"\r\n"+
		"First paragraph.\r\n\r\nSecond paragraph.\r\n")

	if doc.SourceFormat != ir.FormatEmail {
		t.Fatalf("format = %s", doc.SourceFormat)
	}
	if doc.Metadata.Title != "Quarterly update" {
		t.Errorf("subject = %q", doc.Metadata.Title)
	}
	if !strings.Contains(doc.Metadata.Author, "alice@example.com") {
		t.Errorf("from = %q", doc.Metadata.Author)
	}
	if doc.Metadata.CreatedAt == nil || doc.Metadata.CreatedAt.Year() != 2023 {
		t.Errorf("date not parsed: %v", doc.Metadata.CreatedAt)
	}
	bs := doc.Pages[0].Blocks
	if bs[0].Type != ir.Heading || bs[0].Text != "Quarterly update" {
		t.Errorf("subject heading: %+v", bs[0])
	}
	got := blockText(bs)
	if !strings.Contains(got, "paragraph:First paragraph.") || !strings.Contains(got, "paragraph:Second paragraph.") {
		t.Errorf("body paragraphs: %s", got)
	}
}

func TestEncodedSubjectAndQuotedPrintable(t *testing.T) {
	doc := parse(t, "Subject: =?utf-8?q?Caf=C3=A9_r=C3=A9sum=C3=A9?=\r\n"+
		"Content-Type: text/plain; charset=utf-8\r\n"+
		"Content-Transfer-Encoding: quoted-printable\r\n"+
		"\r\n"+
		"Price is =E2=82=AC10 today.\r\n")

	if doc.Metadata.Title != "Café résumé" {
		t.Errorf("encoded subject = %q", doc.Metadata.Title)
	}
	if !strings.Contains(doc.Pages[0].Blocks[len(doc.Pages[0].Blocks)-1].Text, "€10") {
		t.Errorf("quoted-printable body: %+v", doc.Pages[0].Blocks)
	}
}

func TestMultipartAlternativePrefersHTML(t *testing.T) {
	raw := "Subject: Newsletter\r\n" +
		"Content-Type: multipart/alternative; boundary=BND\r\n" +
		"\r\n" +
		"--BND\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"plain fallback\r\n" +
		"--BND\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n\r\n" +
		"<h1>Big News</h1><p>Body <strong>here</strong>.</p>\r\n" +
		"--BND--\r\n"
	doc := parse(t, raw)
	bs := doc.Pages[0].Blocks
	var hasHeading, hasPlain bool
	for _, b := range bs {
		if b.Type == ir.Heading && b.Text == "Big News" {
			hasHeading = true
		}
		if b.Text == "plain fallback" {
			hasPlain = true
		}
	}
	if !hasHeading {
		t.Errorf("html part not used: %s", blockText(bs))
	}
	if hasPlain {
		t.Error("alternative should not include the plain fallback too")
	}
}

func TestMixedWithImageAttachment(t *testing.T) {
	imgB64 := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nFAKEDATA"))
	raw := "Subject: Report\r\n" +
		"Content-Type: multipart/mixed; boundary=MIX\r\n" +
		"\r\n" +
		"--MIX\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"See attached chart.\r\n" +
		"--MIX\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-Disposition: attachment; filename=chart.png\r\n\r\n" +
		imgB64 + "\r\n" +
		"--MIX\r\n" +
		"Content-Type: application/pdf\r\n" +
		"Content-Disposition: attachment; filename=doc.pdf\r\n\r\n" +
		"JUNK\r\n" +
		"--MIX--\r\n"
	doc := parse(t, raw)
	bs := doc.Pages[0].Blocks

	var img, caption *ir.Block
	for _, b := range bs {
		if b.Type == ir.Image {
			img = b
		}
		if b.Type == ir.Caption && strings.Contains(b.Text, "doc.pdf") {
			caption = b
		}
	}
	if img == nil || img.ImageData.Name != "chart.png" || len(img.ImageData.Data) == 0 {
		t.Errorf("image attachment: %+v", img)
	}
	if caption == nil {
		t.Errorf("pdf attachment not noted: %s", blockText(bs))
	}
}

func TestMalformedMessage(t *testing.T) {
	// No headers at all is not a valid RFC 5322 message.
	if _, err := New().Parse(context.Background(), []byte("just some text with no headers")); err == nil {
		t.Error("message without headers should error")
	}
}
