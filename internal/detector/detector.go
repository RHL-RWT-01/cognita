// Package detector identifies a document's format from its content, never
// from its filename, so misnamed uploads are classified correctly.
package detector

import (
	"archive/zip"
	"bytes"
	"errors"
	"regexp"
	"strings"

	"github.com/cognita/cognita/internal/ir"
)

// ErrUnknownFormat is returned when the content matches no supported format.
var ErrUnknownFormat = errors.New("detector: unknown or unsupported document format")

var (
	pdfMagic  = []byte("%PDF-")
	zipMagic  = []byte("PK\x03\x04")
	pngMagic  = []byte("\x89PNG\r\n\x1a\n")
	jpegMagic = []byte("\xff\xd8\xff")
	gifMagic  = []byte("GIF8")
	utf8BOM   = []byte{0xEF, 0xBB, 0xBF}
)

// Detect returns the format of the document contained in data.
func Detect(data []byte) (ir.Format, error) {
	if len(data) == 0 {
		return "", ErrUnknownFormat
	}
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	if bytes.Contains(head, pdfMagic) {
		return ir.FormatPDF, nil
	}
	if bytes.HasPrefix(data, zipMagic) {
		return detectZip(data)
	}
	if bytes.HasPrefix(data, pngMagic) || bytes.HasPrefix(data, jpegMagic) || bytes.HasPrefix(data, gifMagic) {
		return ir.FormatImage, nil
	}
	return detectText(data)
}

// detectZip distinguishes the OOXML package formats by their marker parts.
func detectZip(data []byte) (ir.Format, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrUnknownFormat
	}
	for _, f := range zr.File {
		switch {
		case f.Name == "word/document.xml" || strings.HasPrefix(f.Name, "word/"):
			return ir.FormatDOCX, nil
		case f.Name == "xl/workbook.xml" || strings.HasPrefix(f.Name, "xl/"):
			return ir.FormatXLSX, nil
		case f.Name == "ppt/presentation.xml" || strings.HasPrefix(f.Name, "ppt/"):
			return ir.FormatPPTX, nil
		}
	}
	return "", ErrUnknownFormat
}

// detectText classifies plain-text payloads. HTML documents begin with an
// angle bracket; RFC 5322 messages begin with header fields.
func detectText(data []byte) (ir.Format, error) {
	body := bytes.TrimPrefix(data, utf8BOM)
	trimmed := bytes.TrimLeft(body, " \t\r\n")
	if len(trimmed) == 0 {
		return "", ErrUnknownFormat
	}
	if trimmed[0] == '<' {
		if looksHTML(trimmed) {
			return ir.FormatHTML, nil
		}
		return "", ErrUnknownFormat
	}
	if looksEmail(body) {
		return ir.FormatEmail, nil
	}
	return "", ErrUnknownFormat
}

var htmlTag = regexp.MustCompile(`(?i)<(p|div|table|ul|ol|h[1-6]|span|img|a|body|head|br|li)[\s/>]`)

// looksHTML reports whether the content is HTML: an explicit document
// marker, or at least two distinct structural tags.
func looksHTML(data []byte) bool {
	head := data
	if len(head) > 4096 {
		head = head[:4096]
	}
	lower := bytes.ToLower(head)
	for _, marker := range [][]byte{
		[]byte("<!doctype html"), []byte("<html"), []byte("<head"), []byte("<body"),
	} {
		if bytes.Contains(lower, marker) {
			return true
		}
	}
	seen := map[string]bool{}
	for _, m := range htmlTag.FindAll(lower, -1) {
		seen[string(m)] = true
	}
	return len(seen) >= 2
}

var emailField = regexp.MustCompile(`(?im)^([!-9;-~]+):`)
var essentialHeader = regexp.MustCompile(`(?im)^(from|to|subject|date|received|message-id|mime-version|return-path|delivered-to):`)

// looksEmail reports whether the content begins with an RFC 5322 header
// block: several header fields including at least one essential header.
func looksEmail(data []byte) bool {
	head := data
	if len(head) > 8192 {
		head = head[:8192]
	}
	// Restrict to the header block (up to the first blank line).
	if i := bytes.Index(head, []byte("\r\n\r\n")); i >= 0 {
		head = head[:i]
	} else if i := bytes.Index(head, []byte("\n\n")); i >= 0 {
		head = head[:i]
	}
	if !essentialHeader.Match(head) {
		return false
	}
	return len(emailField.FindAll(head, 3)) >= 2
}
