package docx

import (
	"fmt"
	"strings"
	"time"

	"github.com/cognita/cognita/internal/ir"
)

// parseMetadata builds ir.Metadata from docProps/core.xml (Dublin Core)
// and docProps/app.xml (extended application properties). Either part may
// be absent; a present-but-malformed part is an error.
func parseMetadata(coreXML, appXML []byte) (ir.Metadata, error) {
	var m ir.Metadata
	if len(coreXML) > 0 {
		if err := parseCoreProps(coreXML, &m); err != nil {
			return m, err
		}
	}
	if len(appXML) > 0 {
		if err := parseAppProps(appXML, &m); err != nil {
			return m, err
		}
	}
	return m, nil
}

// parseCoreProps fills m from docProps/core.xml.
func parseCoreProps(data []byte, m *ir.Metadata) error {
	root, err := parseXMLTree(data)
	if err != nil {
		return fmt.Errorf("docx: parse docProps/core.xml: %w", err)
	}
	for _, c := range root.children {
		v := strings.TrimSpace(c.text)
		if v == "" {
			continue
		}
		switch c.name.Local {
		case "title":
			m.Title = v
		case "creator":
			m.Author = v
		case "subject":
			m.Subject = v
		case "keywords":
			m.Keywords = v
		case "language":
			m.Language = v
		case "created":
			m.CreatedAt = parseW3CDTF(v)
		case "modified":
			m.ModifiedAt = parseW3CDTF(v)
		case "lastModifiedBy":
			setCustom(m, "last_modified_by", v)
		case "description":
			setCustom(m, "description", v)
		case "category":
			setCustom(m, "category", v)
		}
	}
	return nil
}

// parseAppProps fills m from docProps/app.xml. The producing application
// name maps to Metadata.Creator (the tool that created the document).
func parseAppProps(data []byte, m *ir.Metadata) error {
	root, err := parseXMLTree(data)
	if err != nil {
		return fmt.Errorf("docx: parse docProps/app.xml: %w", err)
	}
	for _, c := range root.children {
		v := strings.TrimSpace(c.text)
		if v == "" {
			continue
		}
		switch c.name.Local {
		case "Application":
			m.Creator = v
		case "Company":
			setCustom(m, "company", v)
		case "AppVersion":
			setCustom(m, "app_version", v)
		}
	}
	return nil
}

func setCustom(m *ir.Metadata, key, val string) {
	if m.Custom == nil {
		m.Custom = map[string]any{}
	}
	m.Custom[key] = val
}

// w3cdtfLayouts are the W3C-DTF profiles used by dcterms:created and
// dcterms:modified, most specific first.
var w3cdtfLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04Z07:00",
	"2006-01-02T15:04:05",
	"2006-01-02",
	"2006-01",
	"2006",
}

// parseW3CDTF parses a W3C date-time string, returning nil when the value
// is unparseable (bad dates degrade metadata, they do not fail the parse).
func parseW3CDTF(s string) *time.Time {
	for _, layout := range w3cdtfLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}
