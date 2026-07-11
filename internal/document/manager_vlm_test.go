package document

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"testing"

	imageparser "github.com/cognita/cognita/internal/parser/image"

	"github.com/cognita/cognita/internal/ir"
	"github.com/cognita/cognita/internal/parser"
	"github.com/cognita/cognita/internal/vlm"
)

func init() { parser.Register(imageparser.New()) }

// fakeEngine returns a canned transcription for any visual document.
type fakeEngine struct {
	gotMIME string
	gotHint string
}

func (f *fakeEngine) Name() string  { return "fake" }
func (f *fakeEngine) Model() string { return "fake-model" }
func (f *fakeEngine) Supports(fmt ir.Format) bool {
	return fmt == ir.FormatPDF || fmt == ir.FormatImage
}
func (f *fakeEngine) Parse(_ context.Context, req vlm.Request) (*ir.Document, error) {
	f.gotMIME = req.MIME
	f.gotHint = req.LanguageHint
	return vlm.PagesToIR([]string{"# From The Model\n\nTranscribed text."}), nil
}

func tinyPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProcessWithVLMMode(t *testing.T) {
	engine := &fakeEngine{}
	m := NewManager(WithVLM(engine))
	doc, err := m.ProcessWith(context.Background(), tinyPNG(t),
		ProcessOptions{Mode: ModeVLM, LanguageHint: "tha+eng"})
	if err != nil {
		t.Fatal(err)
	}
	if doc.SourceFormat != ir.FormatImage {
		t.Errorf("source format: %s", doc.SourceFormat)
	}
	if got, _ := doc.Metadata.Custom["parse_mode"].(string); got != ModeVLM {
		t.Errorf("parse_mode: %q", got)
	}
	if got, _ := doc.Metadata.Custom["vlm_model"].(string); got != "fake-model" {
		t.Errorf("vlm_model: %q", got)
	}
	if engine.gotMIME != "image/png" {
		t.Errorf("engine MIME: %q", engine.gotMIME)
	}
	if engine.gotHint != "tha+eng" {
		t.Errorf("engine language hint: %q", engine.gotHint)
	}
	if len(doc.Pages) != 1 || doc.Pages[0].Blocks[0].Text != "From The Model" {
		t.Fatalf("content: %+v", doc.Pages)
	}
	// The local parse must have contributed the original raster as preview.
	if doc.Pages[0].Preview == nil || len(doc.Pages[0].Preview.Data) == 0 {
		t.Error("page preview from local parse missing")
	}
	if doc.ID == "" || doc.Metadata.PageCount != 1 {
		t.Errorf("finalize: id=%q pages=%d", doc.ID, doc.Metadata.PageCount)
	}
}

func TestProcessWithVLMUnavailable(t *testing.T) {
	m := NewManager()
	_, err := m.ProcessWith(context.Background(), tinyPNG(t), ProcessOptions{Mode: ModeVLM})
	if !errors.Is(err, vlm.ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
}

// Auto mode must escalate image-based documents (no embedded text) to the
// vision engine.
func TestProcessAutoEscalatesScans(t *testing.T) {
	engine := &fakeEngine{}
	m := NewManager(WithVLM(engine))
	doc, err := m.ProcessWith(context.Background(), tinyPNG(t), ProcessOptions{Mode: ModeAuto})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := doc.Metadata.Custom["parse_mode"].(string); got != ModeVLM {
		t.Errorf("parse_mode: %q (auto should have escalated a scan to vlm)", got)
	}
	if got, _ := doc.Metadata.Custom["parse_mode_requested"].(string); got != ModeAuto {
		t.Errorf("parse_mode_requested: %q", got)
	}
}

// Auto mode without a configured engine must silently use the code path.
func TestProcessAutoWithoutVLM(t *testing.T) {
	m := NewManager()
	doc, err := m.ProcessWith(context.Background(), tinyPNG(t), ProcessOptions{Mode: ModeAuto})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := doc.Metadata.Custom["parse_mode"].(string); got != ModeCode {
		t.Errorf("parse_mode: %q", got)
	}
}

func TestProcessDefaultsToCodeMode(t *testing.T) {
	m := NewManager(WithVLM(&fakeEngine{}))
	doc, err := m.Process(context.Background(), tinyPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := doc.Metadata.Custom["parse_mode"].(string); got != ModeCode {
		t.Errorf("parse_mode: %q", got)
	}
}
