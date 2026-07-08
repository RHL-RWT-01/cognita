package detector

import (
	"archive/zip"
	"bytes"
	"errors"
	"testing"

	"github.com/cognita/cognita/internal/ir"
)

func zipWith(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name    string
		data    []byte
		want    ir.Format
		wantErr bool
	}{
		{"pdf", []byte("%PDF-1.7\n..."), ir.FormatPDF, false},
		{"pdf with junk prefix", append(bytes.Repeat([]byte{0}, 10), []byte("%PDF-1.4")...), ir.FormatPDF, false},
		{"docx", zipWith(t, "[Content_Types].xml", "word/document.xml"), ir.FormatDOCX, false},
		{"xlsx", zipWith(t, "[Content_Types].xml", "xl/workbook.xml"), ir.FormatXLSX, false},
		{"pptx", zipWith(t, "[Content_Types].xml", "ppt/presentation.xml"), ir.FormatPPTX, false},
		{"plain zip", zipWith(t, "hello.txt"), "", true},
		{"html doctype", []byte("<!DOCTYPE html><html><body><p>hi</p></body></html>"), ir.FormatHTML, false},
		{"html fragment", []byte("  <div><p>one</p><ul><li>x</li></ul></div>"), ir.FormatHTML, false},
		{"html with BOM", append([]byte{0xEF, 0xBB, 0xBF}, []byte("<html><head><title>t</title></head></html>")...), ir.FormatHTML, false},
		{"email", []byte("From: a@b.com\r\nTo: c@d.com\r\nSubject: hi\r\n\r\nbody"), ir.FormatEmail, false},
		{"email minimal", []byte("Received: from x\nMessage-ID: <1@x>\n\nbody"), ir.FormatEmail, false},
		{"empty", nil, "", true},
		{"plain text", []byte("hello world, just prose with a: colon"), "", true},
		{"lone angle", []byte("<not really html at all"), "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Detect(tc.data)
			if tc.wantErr {
				if !errors.Is(err, ErrUnknownFormat) {
					t.Fatalf("want ErrUnknownFormat, got %v (format %q)", err, got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
