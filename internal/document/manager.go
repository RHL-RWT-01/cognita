// Package document implements the document manager: the pipeline
// orchestrator that turns raw file bytes into IR.
//
// Pipeline: detect format to look up parser to parse to primitive stages
// (OCR, future enrichers) to layout analysis (when the parser emitted
// primitives) to finalize (document ID, source format, page count).
// Handlers and exporters never touch parsers directly, and new pipeline
// capabilities are added by registering a Stage - the manager itself never
// changes.
package document

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/cognita/cognita/internal/detector"
	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/layout"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/primitive"
	"github.com/cognita/cognita/internal/textnorm"
)

// Stage transforms a primitive document between parsing and layout
// analysis. Stages run in registration order; a stage error fails the
// document (stages must degrade internally when partial results are
// acceptable).
type Stage interface {
	Name() string
	Process(ctx context.Context, pd *primitive.Document) error
}

// Manager runs the parse pipeline. It is safe for concurrent use.
type Manager struct {
	layout *layout.Engine
	stages []Stage
}

// Option configures a Manager.
type Option func(*Manager)

// WithStages appends primitive-pipeline stages (e.g. OCR).
func WithStages(stages ...Stage) Option {
	return func(m *Manager) { m.stages = append(m.stages, stages...) }
}

// NewManager returns a Manager using the default layout engine.
func NewManager(opts ...Option) *Manager {
	m := &Manager{layout: layout.New()}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Process converts raw document bytes into IR. The format is detected from
// content, never from the filename.
func (m *Manager) Process(ctx context.Context, data []byte) (*ir.Document, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("document: empty input: %w", detector.ErrUnknownFormat)
	}
	format, err := detector.Detect(data)
	if err != nil {
		return nil, err
	}
	p, err := parser.Get(format)
	if err != nil {
		return nil, err
	}
	res, err := p.Parse(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("document: parsing %s: %w", format, err)
	}

	var doc *ir.Document
	switch {
	case res == nil:
		return nil, fmt.Errorf("document: parser for %s returned no result", format)
	case res.Document != nil:
		doc = res.Document
	case res.Primitives != nil:
		for _, st := range m.stages {
			if err := st.Process(ctx, res.Primitives); err != nil {
				return nil, fmt.Errorf("document: stage %s: %w", st.Name(), err)
			}
		}
		doc, err = m.layout.Analyze(res.Primitives)
		if err != nil {
			return nil, fmt.Errorf("document: layout analysis: %w", err)
		}
	default:
		return nil, fmt.Errorf("document: parser for %s returned empty result", format)
	}

	doc.SourceFormat = format
	sum := sha256.Sum256(data)
	doc.ID = hex.EncodeToString(sum[:8])
	doc.Metadata.PageCount = len(doc.Pages)
	// Normalize text across every format: expand ligatures, fold exotic
	// spaces, drop zero-width artifacts.
	textnorm.Document(doc)
	// Lift image payloads out of the block tree into per-page Images
	// arrays; blocks keep an ImageRef plus metadata.
	doc.CollectImages()
	return doc, nil
}
