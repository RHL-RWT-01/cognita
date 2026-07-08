package ooxml

import (
	"path"
	"strings"
	"time"
)

// Rel is one relationship entry from a _rels/*.rels part.
type Rel struct {
	ID     string
	Type   string
	Target string
	// External is true when TargetMode="External" (hyperlinks, remote media).
	External bool
}

// Rels maps relationship IDs to their entries.
type Rels map[string]Rel

// ParseRels decodes a .rels part. A nil or empty input yields an empty map.
func ParseRels(data []byte) (Rels, error) {
	out := Rels{}
	if len(data) == 0 {
		return out, nil
	}
	root, err := Parse(data)
	if err != nil {
		return nil, err
	}
	for _, r := range root.Elements("Relationship") {
		out[r.Attr("Id")] = Rel{
			ID:       r.Attr("Id"),
			Type:     r.Attr("Type"),
			Target:   r.Attr("Target"),
			External: strings.EqualFold(r.Attr("TargetMode"), "External"),
		}
	}
	return out, nil
}

// Resolve turns an internal relationship target into a normalized part path
// relative to baseDir (the directory of the part that owns the .rels file).
// External targets are returned unchanged.
func (r Rel) Resolve(baseDir string) string {
	if r.External || r.Target == "" {
		return r.Target
	}
	if strings.HasPrefix(r.Target, "/") {
		return strings.TrimPrefix(r.Target, "/")
	}
	return path.Clean(path.Join(baseDir, r.Target))
}

// RelsPathFor returns the .rels part path for a given part path, e.g.
// "xl/workbook.xml" -> "xl/_rels/workbook.xml.rels".
func RelsPathFor(part string) string {
	dir, file := path.Split(part)
	return path.Join(dir, "_rels", file+".rels")
}

// Core holds the Dublin Core / OOXML document properties shared by every
// package format.
type Core struct {
	Title      string
	Author     string
	Subject    string
	Keywords   string
	Created    *time.Time
	Modified   *time.Time
	Language   string
	Additional map[string]string
}

// ParseCore reads a docProps/core.xml part. Missing input yields a zero
// Core, never an error.
func ParseCore(data []byte) Core {
	c := Core{Additional: map[string]string{}}
	if len(data) == 0 {
		return c
	}
	root, err := Parse(data)
	if err != nil {
		return c
	}
	for _, el := range root.Children {
		val := strings.TrimSpace(el.InnerText())
		if val == "" {
			continue
		}
		switch el.Name.Local {
		case "title":
			c.Title = val
		case "creator":
			c.Author = val
		case "subject":
			c.Subject = val
		case "keywords":
			c.Keywords = val
		case "language":
			c.Language = val
		case "created":
			if t, err := time.Parse(time.RFC3339, val); err == nil {
				c.Created = &t
			}
		case "modified":
			if t, err := time.Parse(time.RFC3339, val); err == nil {
				c.Modified = &t
			}
		case "description", "category", "lastModifiedBy":
			c.Additional[el.Name.Local] = val
		}
	}
	return c
}
