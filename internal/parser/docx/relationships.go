package docx

import (
	"fmt"
	"path"
	"strings"
)

// relationship is one entry from a package relationships part.
type relationship struct {
	id     string
	typ    string
	target string
	// mode is "External" for targets outside the package (URLs), empty or
	// "Internal" for package parts.
	mode string
}

// external reports whether the relationship points outside the package.
func (r relationship) external() bool { return r.mode == "External" }

// relationships maps relationship IDs (r:id / r:embed values) to their
// targets for one source part.
type relationships map[string]relationship

// parseRelationships parses a .rels part (word/_rels/document.xml.rels).
// A nil/empty part yields an empty, usable map.
func parseRelationships(data []byte) (relationships, error) {
	rels := relationships{}
	if len(data) == 0 {
		return rels, nil
	}
	root, err := parseXMLTree(data)
	if err != nil {
		return nil, fmt.Errorf("docx: parse word/_rels/document.xml.rels: %w", err)
	}
	for _, r := range root.childrenNamed("Relationship") {
		rel := relationship{
			id:     r.attr("Id"),
			typ:    r.attr("Type"),
			target: r.attr("Target"),
			mode:   r.attr("TargetMode"),
		}
		if rel.id != "" {
			rels[rel.id] = rel
		}
	}
	return rels, nil
}

// resolvePartPath turns a relationship target into a normalized archive
// path, resolved relative to the source part's directory (word/ for
// document.xml). Absolute targets ("/word/media/x.png") are taken as-is.
func resolvePartPath(baseDir, target string) string {
	if strings.HasPrefix(target, "/") {
		return path.Clean(strings.TrimPrefix(target, "/"))
	}
	return path.Clean(path.Join(baseDir, target))
}
