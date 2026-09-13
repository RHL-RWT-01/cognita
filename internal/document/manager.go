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
	"net/http"

	"github.com/cognita/cognita/internal/detector"
	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/layout"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/primitive"
	"github.com/cognita/cognita/internal/progress"
	"github.com/cognita/cognita/internal/textnorm"
	"github.com/cognita/cognita/internal/vlm"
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
	vlm    vlm.Engine
	cache  Cache
}

// Option configures a Manager.
type Option func(*Manager)

// WithStages appends primitive-pipeline stages (e.g. OCR).
func WithStages(stages ...Stage) Option {
	return func(m *Manager) { m.stages = append(m.stages, stages...) }
}

// WithVLM enables the vision-model parse mode using the given engine.
func WithVLM(e vlm.Engine) Option {
	return func(m *Manager) { m.vlm = e }
}

// WithCache enables caching of deterministic (code-pipeline) parse results.
func WithCache(c Cache) Option {
	return func(m *Manager) { m.cache = c }
}

// Cached returns a previously parsed result for these inputs without
// parsing, when caching is enabled and the request targets the deterministic
// code pipeline. Callers use it to serve repeat parses instantly and without
// consuming compute or quota.
func (m *Manager) Cached(data []byte, opts ProcessOptions) (*ir.Document, bool) {
	if m.cache == nil || len(data) == 0 {
		return nil, false
	}
	if opts.Mode != "" && opts.Mode != ModeCode {
		return nil, false
	}
	return m.cache.Get(cacheKey(data, opts.LanguageHint))
}

// VLM returns the configured vision engine, or nil when VLM mode is off.
func (m *Manager) VLM() vlm.Engine { return m.vlm }

// NewManager returns a Manager using the default layout engine.
func NewManager(opts ...Option) *Manager {
	m := &Manager{layout: layout.New()}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// ProcessOptions selects how a document is parsed.
type ProcessOptions struct {
	// Mode is "code" (deterministic pipeline, the default), "vlm"
	// (vision-model transcription for visual formats) or "auto" (code
	// pipeline, escalating to the vision model when the document looks
	// scanned or yields too little text).
	Mode string
	// LanguageHint is the client's language spec ("tha+eng"), forwarded to
	// the vision model as a hint. The OCR stage reads its own hint from ctx.
	LanguageHint string
	// Instructions is an optional client-supplied prompt addendum for the
	// vision model (ignored in code mode).
	Instructions string
}

// Parse modes.
const (
	ModeCode = "code"
	ModeVLM  = "vlm"
	ModeAuto = "auto"
)

// Process converts raw document bytes into IR using the default code
// pipeline. The format is detected from content, never from the filename.
func (m *Manager) Process(ctx context.Context, data []byte) (*ir.Document, error) {
	return m.ProcessWith(ctx, data, ProcessOptions{})
}

// ProcessWith converts raw document bytes into IR using the selected mode.
// VLM mode requires a configured engine and applies to formats the engine
// supports natively (PDF, images); other formats fall back to the code
// pipeline, with the effective mode recorded in Metadata.Custom.
func (m *Manager) ProcessWith(ctx context.Context, data []byte, opts ProcessOptions) (*ir.Document, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("document: empty input: %w", detector.ErrUnknownFormat)
	}
	format, err := detector.Detect(data)
	if err != nil {
		return nil, err
	}
	progress.Report(ctx, progress.Event{Stage: "detect", Message: string(format)})

	switch opts.Mode {
	case ModeVLM:
		if m.vlm == nil {
			return nil, vlm.ErrUnavailable
		}
		if m.vlm.Supports(format) {
			return m.processVLM(ctx, data, format, opts)
		}
		// Non-visual format: the code pipeline is authoritative anyway
		// (explicit structure); note the fallback for the caller.
		doc, err := m.processCode(ctx, data, format, true)
		if err != nil {
			return nil, err
		}
		m.finalize(doc, format, data, ModeCode)
		setCustom(doc, "parse_mode_requested", ModeVLM)
		return doc, nil

	case ModeAuto:
		if m.vlm == nil || !m.vlm.Supports(format) {
			break // plain code pipeline below
		}
		res, err := m.parseRaw(ctx, data, format)
		if err != nil {
			return nil, err
		}
		if res.Primitives != nil && looksScanned(res.Primitives) {
			doc, err := m.processVLM(ctx, data, format, opts)
			if err != nil {
				return nil, err
			}
			setCustom(doc, "parse_mode_requested", ModeAuto)
			return doc, nil
		}
		// Born-digital: finish the code pipeline on the primitives we
		// already parsed.
		doc, err := m.completeCode(ctx, res, true)
		if err != nil {
			return nil, err
		}
		m.finalize(doc, format, data, ModeCode)
		setCustom(doc, "parse_mode_requested", ModeAuto)
		return doc, nil
	}

	// Deterministic code pipeline — cacheable by content + language.
	if m.cache != nil {
		key := cacheKey(data, opts.LanguageHint)
		if doc, ok := m.cache.Get(key); ok {
			return doc, nil
		}
		doc, err := m.processCode(ctx, data, format, true)
		if err != nil {
			return nil, err
		}
		m.finalize(doc, format, data, ModeCode)
		m.cache.Put(key, doc)
		return doc, nil
	}

	doc, err := m.processCode(ctx, data, format, true)
	if err != nil {
		return nil, err
	}
	m.finalize(doc, format, data, ModeCode)
	return doc, nil
}

// processCode runs the deterministic pipeline: parser, primitive stages
// (skipped when runStages is false), layout analysis.
func (m *Manager) processCode(ctx context.Context, data []byte, format ir.Format, runStages bool) (*ir.Document, error) {
	res, err := m.parseRaw(ctx, data, format)
	if err != nil {
		return nil, err
	}
	return m.completeCode(ctx, res, runStages)
}

// parseRaw runs only the format parser, returning its raw result.
func (m *Manager) parseRaw(ctx context.Context, data []byte, format ir.Format) (*parser.Result, error) {
	p, err := parser.Get(format)
	if err != nil {
		return nil, err
	}
	progress.Report(ctx, progress.Event{Stage: "parse", Message: "extracting " + string(format)})
	res, err := p.Parse(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("document: parsing %s: %w", format, err)
	}
	if res == nil || (res.Document == nil && res.Primitives == nil) {
		return nil, fmt.Errorf("document: parser for %s returned no result", format)
	}
	return res, nil
}

// completeCode finishes the deterministic pipeline on a parser result:
// primitive stages (when runStages) and layout analysis.
func (m *Manager) completeCode(ctx context.Context, res *parser.Result, runStages bool) (*ir.Document, error) {
	if res.Document != nil {
		return res.Document, nil
	}
	if runStages {
		for _, st := range m.stages {
			progress.Report(ctx, progress.Event{Stage: "stage", Message: st.Name()})
			if err := st.Process(ctx, res.Primitives); err != nil {
				return nil, fmt.Errorf("document: stage %s: %w", st.Name(), err)
			}
		}
	}
	progress.Report(ctx, progress.Event{Stage: "layout", Message: "recovering structure"})
	doc, err := m.layout.Analyze(res.Primitives)
	if err != nil {
		return nil, fmt.Errorf("document: layout analysis: %w", err)
	}
	return doc, nil
}

// looksScanned reports whether a primitive document is predominantly
// image-based - pages carrying their own raster, or too little embedded
// text to be a born-digital document. Such documents benefit most from
// vision-model parsing.
func looksScanned(pd *primitive.Document) bool {
	if len(pd.Pages) == 0 {
		return false
	}
	withPreview, chars := 0, 0
	for _, p := range pd.Pages {
		if p.Preview != nil {
			withPreview++
		}
		for _, f := range p.Fragments {
			chars += len(f.Text)
		}
	}
	if withPreview*2 >= len(pd.Pages) {
		return true
	}
	// Under ~200 characters per page: image-only or nearly so.
	return chars < 200*len(pd.Pages)
}

// processVLM transcribes the document with the vision engine while running
// a lightweight local parse (no OCR) in parallel: the local result supplies
// page previews, dimensions and document metadata; the vision result
// supplies the content.
func (m *Manager) processVLM(ctx context.Context, data []byte, format ir.Format, opts ProcessOptions) (*ir.Document, error) {
	local := make(chan *ir.Document, 1)
	go func() {
		defer func() {
			if recover() != nil {
				local <- nil // previews are best-effort, never fail VLM mode
			}
		}()
		d, err := m.processCode(ctx, data, format, false)
		if err != nil {
			local <- nil
			return
		}
		local <- d
	}()

	doc, err := m.vlm.Parse(ctx, vlm.Request{
		Data:         data,
		Format:       format,
		MIME:         mimeFor(format, data),
		LanguageHint: opts.LanguageHint,
		Instructions: opts.Instructions,
	})
	if err != nil {
		return nil, err
	}

	if codeDoc := <-local; codeDoc != nil {
		// Title, author and dates come from the file itself; keep any
		// custom annotations the engine attached (e.g. vlm_truncated).
		engineCustom := doc.Metadata.Custom
		doc.Metadata = codeDoc.Metadata
		for k, v := range engineCustom {
			setCustom(doc, k, v)
		}
		for i, p := range doc.Pages {
			if i >= len(codeDoc.Pages) {
				break
			}
			cp := codeDoc.Pages[i]
			p.Preview = cp.Preview
			p.Width, p.Height, p.Unit = cp.Width, cp.Height, cp.Unit
		}
	}
	m.finalize(doc, format, data, ModeVLM)
	setCustom(doc, "vlm_provider", m.vlm.Name())
	setCustom(doc, "vlm_model", m.vlm.Model())
	return doc, nil
}

// finalize applies the invariant closing steps of every pipeline.
func (m *Manager) finalize(doc *ir.Document, format ir.Format, data []byte, mode string) {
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
	setCustom(doc, "parse_mode", mode)
	doc.IRVersion = ir.IRVersion
	// Middle-end analysis passes: statistics, section outline, diagnostics.
	// Runs after ocr_engine/parse_mode are recorded so stats can read them.
	doc.Analyze()
}

func setCustom(doc *ir.Document, key string, val any) {
	if doc.Metadata.Custom == nil {
		doc.Metadata.Custom = map[string]any{}
	}
	doc.Metadata.Custom[key] = val
}

// mimeFor maps a detected format to the concrete media type sent to the
// vision model; images are sniffed from content.
func mimeFor(format ir.Format, data []byte) string {
	switch format {
	case ir.FormatPDF:
		return "application/pdf"
	case ir.FormatImage:
		return http.DetectContentType(data)
	default:
		return "application/octet-stream"
	}
}
