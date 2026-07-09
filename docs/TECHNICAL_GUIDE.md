# Cognita — Technical Guide

A detailed walkthrough of how Cognita works, subsystem by subsystem, and
exactly which technologies and libraries each part uses.

> **The one-sentence mental model:** Cognita is a *compiler for documents*.
> Every input format is lowered into one common **Intermediate
> Representation (IR)**, and every output (Markdown, HTML, text, JSON, RAG
> chunks, page images) is rendered from that IR. Parsers only ever produce
> IR; exporters only ever consume IR; nothing in between knows or cares what
> the original file format was.

---

## 1. The dependency story (read this first)

Cognita's defining constraint is that the **entire parsing engine is pure Go
standard library** — no third-party parsing libraries, no ML models, no
native/CGo bindings, no cloud calls. The PDF parser, OCR engine, layout
analysis, image compositing and page rendering are all written from first
principles on top of `encoding/xml`, `archive/zip`, `compress/flate`,
`image/*`, `net/mail`, `mime/*`, etc.

| Dependency | When it's used | Why it's optional |
|---|---|---|
| **Go standard library** | Everything: parsing, OCR, layout, rendering, HTTP API | The whole engine |
| `go.mongodb.org/mongo-driver` | Only the API-key auth layer (`internal/apikey/mongostore`) | Only pulled in when `COGNITA_AUTH_ENABLED=true` |
| **Tesseract binary** (external, optional) | Production-grade OCR for scanned pages | Shelled out to; no CGo. Falls back to the built-in pure-Go OCR when absent |

`go.mod` confirms this: the *only* `require` is the MongoDB driver (plus its
transitive indirect deps). Everything else you see below is a Go stdlib
package.

Why it matters (see `memory/cognita-mandate.md`): Cognita is built for
**enterprise, on-prem, air-gapped** deployment. No data leaves the box, no
GPU, deterministic byte-identical output on every run.

---

## 2. The pipeline

```
raw bytes
   │
   ▼
[detector]  content-sniff the format (never trust the filename)
   │
   ▼
[parser]    format-specific → produces EITHER:
   │            • ir.Document   (structure is explicit: DOCX/XLSX/PPTX/HTML/email)
   │            • primitive.Document (coordinates only: PDF, images)
   ▼
[primitive stages]  OCR fills in text for scanned pages/images
   │
   ▼
[layout engine]  ONLY for primitive docs: group fragments → lines → blocks,
   │              classify headings/lists/tables/columns, recover reading order
   ▼
[textnorm]  normalize text (ligatures, unicode spaces, soft hyphens)
   │
   ▼
ir.Document  ← the common representation
   │
   ├──► [exporters]  markdown / html / text / json
   ├──► [chunker]    structure-aware RAG chunks
   └──► [render]     one raster image per page
```

The orchestrator is **`internal/document/manager.go`**. It ties detect →
parse → stages → layout → finalize together. Handlers and exporters never
touch parsers directly. New capabilities plug in as a `Stage` (a primitive
transformer) or a new `Parser`/`Exporter` — the manager itself never changes.

Key design invariant: **every heuristic decision carries a confidence score
below 1.0; explicit facts (a DOCX heading style, an XLSX cell) keep 1.0.**

---

## 2a. Full architecture (end-to-end)

The diagram below traces a request from the wire all the way to output,
naming every component and the two paths a document can take through the
core: the **structured path** (Office/HTML/email parsers emit IR directly)
and the **primitive path** (PDF/image parsers emit coordinates that OCR and
the layout engine turn into IR).

```mermaid
flowchart TB
    %% ===================== CLIENT / API =====================
    Client(["Client<br/>curl · console · SDK"]) -->|"HTTP upload"| MW

    subgraph API_LAYER["internal/api — HTTP surface (net/http, Go 1.22 routing)"]
        direction TB
        MW["middleware.go<br/>request logging · upload-size limit · API-key auth"]
        Routes["api.go · handlers.go · documents.go<br/>/v1/parse · /export · /chunk · /documents · /pages/.../image"]
        MW --> Routes
    end

    subgraph AUTH["internal/apikey — optional auth (COGNITA_AUTH_ENABLED)"]
        direction TB
        Validator["Validator interface<br/>Valid(ctx, key)"]
        Mongo[("mongostore<br/>go.mongodb.org/mongo-driver<br/>(the ONLY 3rd-party dep)")]
        Validator -. concrete backend .-> Mongo
    end
    MW -. "validate key" .-> Validator

    subgraph CFG["internal/config"]
        Conf["defaults < JSON file < env<br/>dotenv.go loads .env first"]
    end
    Conf -. "COGNITA_* settings" .-> API_LAYER
    Conf -. "OCR engine · auth · limits" .-> Manager

    %% ===================== ORCHESTRATOR =====================
    Routes -->|"raw bytes"| Manager

    subgraph CORE["internal/document/manager.go — the orchestrator (detect → parse → stages → layout → finalize)"]
        direction TB

        Detect["1 · internal/detector<br/>content-sniff format (never the filename)<br/>%PDF · PNG/JPEG magic · PK-zip parts · HTML sig · RFC 5322"]

        Detect --> Registry{{"2 · internal/parser<br/>global registry — Parser.Parse()<br/>self-registered at startup"}}

        %% ---- Structured parsers (emit IR directly) ----
        subgraph SP["Structured parsers → ir.Document (structure is explicit)"]
            direction TB
            Docx["docx<br/>WordprocessingML"]
            Xlsx["xlsx<br/>worksheet → Table"]
            Pptx["pptx<br/>slide → Page"]
            Html["html<br/>hand-written tokenizer+DOM"]
            Email["email<br/>net/mail · MIME tree"]
            OOXML["ooxml (shared ZIP+XML reader)"]
            Docx --- OOXML
            Xlsx --- OOXML
            Pptx --- OOXML
            Email -. "HTML bodies" .-> Html
        end

        %% ---- Primitive parsers (emit coordinates only) ----
        subgraph PP["Primitive parsers → primitive.Document (coordinates only)"]
            direction TB
            PDF["pdf (~4,700 LOC, from scratch)<br/>lexer · object · document/xref · pages<br/>filter · content-VM · font · encoding · sfnt · images"]
            Image["image<br/>full-page raster → Page.Preview"]
        end

        Registry --> SP
        Registry --> PP

        %% ---- Primitive pipeline: OCR ----
        subgraph OCRS["3 · internal/ocr — primitive Stage (image → positioned words)"]
            direction TB
            OcrStage["stage.go<br/>no native text? OCR images → fragments"]
            EngSel{"engine (COGNITA_OCR_ENGINE)"}
            Builtin["builtin.go — pure Go<br/>Otsu → deskew → CC-segment → template match"]
            Tess["tesseract.go — shells out to<br/>tesseract binary (no CGo), parses TSV"]
            Imaging["internal/imaging<br/>decode · grayscale · Otsu · deskew · CCA"]
            OcrStage --> EngSel
            EngSel -->|"builtin / auto-fallback"| Builtin
            EngSel -->|"tesseract / auto"| Tess
            Builtin --- Imaging
        end
        PP --> OcrStage

        %% ---- Layout engine (primitive → IR) ----
        subgraph LAY["4 · internal/layout — structure recovery (primitive docs ONLY)"]
            direction TB
            Deco["decorations.go<br/>underline/strike/highlight"]
            Lines["lines.go → baseline lines"]
            Blocks["blocks.go → blocks · reading order · columns"]
            Tables["tables.go → Table blocks · colspans"]
            Classify["classify.go → headings/lists/code/furniture"]
            LEngine["engine.go — orchestrates · assigns confidence"]
            Deco --> Lines --> Blocks --> Tables --> Classify --> LEngine
        end
        OcrStage --> Deco

        %% ---- Fonts feed OCR + render ----
        Font["internal/font<br/>embedded bitmap glyphs"]
        Font -. "glyph templates" .-> Builtin

        %% ---- Text normalization ----
        Norm["5 · internal/textnorm<br/>ligatures · unicode spaces · soft hyphens"]

        SP --> Norm
        LEngine --> Norm
    end

    %% ===================== IR =====================
    Norm --> IR

    subgraph IRPKG["internal/ir — the narrow waist (Document → Page → Block → Span)"]
        IR["ir.Document<br/>ID = SHA-256 content hash · BBox · confidence · metadata map"]
    end

    %% ===================== CONSUMERS =====================
    IR --> Exporters
    IR --> Chunker
    IR --> Render
    IR --> Store

    subgraph OUT["Consumers — IR in, output out (nothing here knows the source format)"]
        direction TB
        subgraph Exporters["internal/exporter"]
            MD["markdown"]
            HTMLo["html"]
            TXT["text"]
            JSONo["json (full IR)"]
        end
        Chunker["internal/chunk<br/>structure-aware RAG chunks<br/>heading-path breadcrumb · block IDs"]
        Render["internal/render<br/>geometric.go (PDF/OCR) · flow.go (DOCX) · raster passthrough"]
    end
    Render -. "draws IR text" .-> Font

    subgraph STOR["internal/storage"]
        Store[("Store interface<br/>storage/memory (bounded)<br/>disk/DB pluggable")]
    end

    Exporters -->|"markdown/html/text/json"| Resp(["HTTP response"])
    Chunker -->|"chunks"| Resp
    Render -->|"page PNG"| Resp
    Store -->|"stored IR · re-export · re-chunk"| Resp
    Resp --> Client

    %% ===================== STARTUP =====================
    subgraph CMD["cmd — binaries"]
        Server["cmd/server<br/>registers parsers · wires OCR/storage/auth · graceful shutdown"]
        Genkey["cmd/genkey<br/>mints API key → Mongo"]
    end
    Server -. "registers" .-> Registry
    Server -. "starts" .-> API_LAYER
    Genkey -. "writes key" .-> Mongo

    classDef struct fill:#1f6feb22,stroke:#1f6feb,color:#c9d1d9;
    classDef prim fill:#a3711022,stroke:#d29922,color:#c9d1d9;
    classDef core fill:#23863622,stroke:#238636,color:#c9d1d9;
    classDef irc fill:#8957e522,stroke:#8957e5,color:#c9d1d9;
    class SP,Docx,Xlsx,Pptx,Html,Email,OOXML struct;
    class PP,PDF,Image,OCRS,OcrStage,Builtin,Tess,Imaging,EngSel,LAY,Deco,Lines,Blocks,Tables,Classify,LEngine prim;
    class IR,IRPKG irc;
```

**How to read it, following the actual flow:**

1. **API layer** (`internal/api`) — the request hits middleware (logging,
   upload cap, optional API-key auth via `internal/apikey` → MongoDB), then a
   thin handler. `internal/config` supplies every `COGNITA_*` knob.
2. **Detect** (`internal/detector`) — format is sniffed from bytes, never the
   filename.
3. **Parse** (`internal/parser` registry) — the file splits into one of two
   paths:
   - **Structured path** (blue): DOCX/XLSX/PPTX/HTML/email emit a fully
     structured `ir.Document` directly and **skip OCR and layout entirely**.
   - **Primitive path** (amber): PDF/image emit a `primitive.Document` of raw
     coordinates.
4. **OCR** (`internal/ocr`, a primitive Stage) — pages with no native text get
   their images recognized into positioned fragments; engine is chosen by
   config (`builtin` pure-Go / `tesseract` / `auto`).
5. **Layout** (`internal/layout`) — coordinate fragments become real structure
   (lines → blocks → tables, headings/lists classified), each with a
   confidence score.
6. **Normalize** (`internal/textnorm`) — both paths converge here for clean
   text.
7. **IR** (`internal/ir`, purple) — the narrow waist. Content-hash ID makes
   output deterministic.
8. **Consumers** — exporters (markdown/html/text/json), the RAG chunker, the
   page renderer, and storage all read **only** IR; none of them can tell what
   the original format was. Results flow back out as the HTTP response.

`cmd/server` wires the whole graph at startup (registering parsers, selecting
the OCR engine, storage, and auth); `cmd/genkey` seeds the API-key store.

---

## 3. The Intermediate Representation (IR) — the heart

**Package:** `internal/ir` · **Libraries:** stdlib only (`time`, `strings`)

The IR is Go structs first; JSON is just one serialization. Hierarchy:

```
Document
 └── Page          (number, width/height, unit, preview image)
      └── Block     (heading | paragraph | table | image | list | list_item |
      │              quote | code | header | footer | caption | page_number)
      │    ├── Span      (styled inline text runs: bold/italic/super/sub/…)
      │    └── Children  (nested blocks, e.g. list items, table cells)
      └── Images    (PageImage: binary payload + placement + anchor block)
```

Every `Block` carries: a deterministic ID (e.g. `p1-b0`), page number,
optional bounding box (`BBox`, top-left origin, Y-down, points), a
reading-order index, a confidence score, style info, optional children, and
an open-ended metadata map. That open map + additive struct evolution is how
future fields (embeddings, entities, summaries) get added without breaking
compatibility.

The `Document.ID` is a **content hash (SHA-256)** — identical input → identical
ID, which underpins determinism.

Supported source formats (informational only; consumers must **not** branch on
it): `pdf`, `docx`, `xlsx`, `pptx`, `html`, `email`, `image`.

---

## 4. Format detection

**Package:** `internal/detector` · **Libraries:** `archive/zip`, `bytes`,
`regexp`, `strings`

Format is decided from **content, never the filename**, so misnamed uploads
still work:

- `%PDF-` magic → **PDF**
- PNG/JPEG/GIF magic bytes → **image**
- `PK\x03\x04` (ZIP) → open the container and look at which parts exist:
  - `word/…` → **DOCX**
  - `xl/…` → **XLSX**
  - `ppt/…` → **PPTX**
- HTML signature (`<!doctype html`, `<html`, common tags) → **HTML**
- RFC 5322 headers → **email**

Returns `ErrUnknownFormat` if nothing matches.

---

## 5. The parsers (one per format)

Every parser implements the same tiny interface (`internal/parser/parser.go`):

```go
type Parser interface {
    Format() ir.Format
    Parse(ctx, data []byte) (*Result, error)  // Result = Document XOR Primitives
}
```

Parsers self-register into a global registry (like `database/sql` drivers).
`cmd/server/main.go` registers pdf, docx, xlsx, pptx, html, email, image at
startup.

### 5.1 PDF — the crown jewel (written from scratch)

**Package:** `internal/parser/pdf` (~4,700 lines) · **Libraries:** `compress/flate`,
`compress/zlib`, `image`, `image/color`, `image/jpeg`, `image/png`,
`encoding/binary`, `math`, `strconv` — **no PDF library at all.**

This is a from-first-principles PDF implementation. Files and responsibilities:

| File | Job |
|---|---|
| `lexer.go` | Tokenizer for PDF's object syntax (numbers, names, strings, dicts, arrays, streams) |
| `object.go` | The PDF object model (indirect objects, references, dicts, streams) |
| `document.go` | Cross-reference table / xref streams, object resolution, trailer, document assembly |
| `pages.go` | Walks the page tree, resolves inherited attributes (MediaBox, Resources) |
| `filter.go` | Stream decode chain: **FlateDecode** (zlib/flate), LZW, ASCIIHex, ASCII85, RunLength, with `/DecodeParms` predictors. Image-only codecs (DCTDecode, JPXDecode, CCITTFax, JBIG2) are passed through to the image consumer |
| `content.go` | The content-stream interpreter: a mini graphics VM that tracks the CTM (transformation matrix), text matrix, and emits positioned text **fragments** and image placements. Converts PDF's bottom-left coords to top-left |
| `font.go` | Font decoding: simple vs Type0/CID fonts, `/Widths`, `/Encoding` + `/Differences`, `/ToUnicode` CMaps → maps character codes to Unicode + advances |
| `encoding.go` | Standard PDF encodings (StandardEncoding, WinAnsi, MacRoman) and glyph-name → rune tables |
| `sfnt.go` | Parses embedded TrueType/OpenType font programs: inverts the `cmap` table (formats 4 & 12) to recover glyph-ID → Unicode when the PDF omits `/ToUnicode` |
| `images.go` | Extracts image XObjects; **composes `/SMask` soft masks and stencil `/Mask` into real PNG transparency**; passes JPEGs through byte-for-byte |

**Output:** a `primitive.Document` (coordinate fragments + images), *not*
structured IR — because a PDF only knows *where* ink is, not that "this run of
text is a heading." Structure recovery is the layout engine's job (§7).

Defensive throughout: a hostile/corrupt font or stream returns what was
decoded so far rather than crashing.

### 5.2 DOCX (Word)

**Package:** `internal/parser/docx` · **Libraries:** `archive/zip`,
`encoding/xml`, `crypto/sha256`, `regexp`, `time` (stdlib only)

A DOCX is a ZIP of Office Open XML (WordprocessingML) parts. Because Word
makes structure **explicit**, this parser emits a fully structured
`ir.Document` — **no layout analysis needed**. Parts consumed:

| Part | Used for |
|---|---|
| `word/document.xml` | Body content (paragraphs, runs, tables) |
| `word/styles.xml` | Style definitions + `basedOn` inheritance → heading levels |
| `word/numbering.xml` | List definitions (bullet vs numbered) |
| `word/_rels/document.xml.rels` | Hyperlink and image relationship targets |
| `docProps/core.xml` | Dublin Core metadata (title, author, dates) |
| `docProps/app.xml` | Application metadata |
| `word/media/*` | Embedded image bytes |

Files: `docx.go` (entry), `document.go` (body walk), `styles.go`,
`numbering.go`, `relationships.go`, `metadata.go`, `table.go`, `builder.go`,
`xmltree.go`. DOCX has no fixed pagination → the whole body is a single
`ir.Page` unless explicit page breaks appear.

### 5.3 XLSX (Excel)

**Package:** `internal/parser/xlsx` · **Libraries:** shared `ooxml` reader,
`archive/zip`, `encoding/xml`, `strconv`, `sort`

Each worksheet → one `ir.Page` whose content is a single **Table block**.
Handles: shared-string table, inline strings, booleans, and **serial-date
values** (Excel's numeric date encoding → real dates), cell styles
(`styles.go`). A `maxCells` cap keeps memory bounded on pathologically sparse
or huge sheets. Fully structured output; no layout analysis.

### 5.4 PPTX (PowerPoint)

**Package:** `internal/parser/pptx` · **Libraries:** shared `ooxml`,
`archive/zip`, `encoding/xml`, `path`, `strings`

Each slide → one `ir.Page`. Title placeholders → headings; body text →
paragraphs and bullet lists; embedded tables → table blocks; pictures → image
blocks. `slide.go` does the per-slide shape walk. Fully structured; no layout
analysis.

### 5.5 Shared OOXML reader

**Package:** `internal/parser/ooxml` · **Libraries:** `archive/zip`,
`encoding/xml`, `io`, `path`

The common plumbing for DOCX/XLSX/PPTX: a ZIP part reader (`Container` map of
path → bytes), a generic **ordered** XML tree, and relationship (`rels.go`) +
core-properties parsing. Ordered tree matters — document order is semantic.

### 5.6 HTML

**Package:** `internal/parser/html` · **Libraries:** stdlib only
(`encoding/base64`, `strings`, `strconv`) — **hand-written tokenizer + DOM
builder, no `golang.org/x/net/html`.**

Files: `tokenizer.go` (tolerant HTML tokenizer), `html.go` (DOM build + IR
conversion), `convert.go`, `entities.go` (named/numeric entity decoding).
Recovers headings, paragraphs, lists, tables, blockquotes, `<pre>`, links,
inline styling and images (including `data:` URIs). Because the DOM already
expresses structure, output is fully structured IR. Also reused by the email
parser for HTML bodies.

### 5.7 Email (.eml)

**Package:** `internal/parser/email` · **Libraries:** `net/mail`, `mime`,
`mime/multipart`, `mime/quotedprintable`, `encoding/base64` (all stdlib)

Parses RFC 5322 messages: decodes MIME structure and transfer encodings
(base64, quoted-printable), turns subject/envelope/body into IR. `mime.go`
handles the MIME tree. HTML bodies are routed through the HTML parser (§5.6);
image attachments become image blocks. Non-image attachments are surfaced but
**not** recursively parsed (keeps the parser free of a dependency on the
document manager).

### 5.8 Image (scanned pages & photos)

**Package:** `internal/parser/image` · **Libraries:** `image`, `image/png`,
`image/jpeg`, `image/gif` (decoders registered via blank import)

Deliberately minimal: emits **one page whose sole content is the full-page
image primitive**, and stores the raster as `Page.Preview`. It does *no* text
recovery — that's the OCR stage's job (§6), which treats a scanned PDF page
and an uploaded photo identically. Single flow for every raster source.

---

## 6. OCR subsystem

**Package:** `internal/ocr` · **Pluggable, two engines**

OCR is a **primitive pipeline stage** (`stage.go`): any page that has (almost)
no native text but carries raster images gets its images recognized, and the
recognized **words become primitive fragments** — so OCR'd pages flow through
the *same* layout engine as born-digital pages. One structure-recovery path
for everything.

```go
type Engine interface { /* image → positioned words */ }
```

Engine selection is **configuration, not code** (`COGNITA_OCR_ENGINE`):

### 6.1 Built-in engine (`builtin.go`) — zero dependency, pure Go

**Libraries:** `internal/imaging`, `internal/font`, `image`, `math`, `sort`

Pipeline: **Otsu binarization → projection-profile deskew → connected-component
glyph segmentation → template classification** against the embedded bitmap
font (`internal/font`). Built for clean machine-printed text; fully
deterministic; **always available**. `font.go` here holds the OCR-specific
glyph templates.

### 6.2 Tesseract adapter (`tesseract.go`) — optional, production-grade

**Libraries:** `os/exec`, `image/png`, `strconv`, `strings` — **shells out to a
locally installed `tesseract` binary, no CGo, no Go dependency.**

Renders each image to PNG, invokes Tesseract, parses its **TSV output** into
positioned words. Configurable binary path (`COGNITA_TESSERACT_PATH`) and
languages (`COGNITA_OCR_LANGUAGES`).

### 6.3 `"auto"` mode

Prefers Tesseract when the binary is installed; silently falls back to the
built-in engine otherwise. **Deployments upgrade OCR quality by installing a
binary — no code change, no redeploy.**

### 6.4 Imaging primitives (`internal/imaging`)

**Libraries:** `image`, `image/color`, `image/{png,jpeg,gif}`, `math`

The reusable pure-Go raster ops the OCR pipeline needs: decode, grayscale,
**Otsu binarization**, deskew, connected-component analysis. Knows nothing
about OCR — usable by any stage that works on page images.

---

## 7. Layout engine — structure recovery

**Package:** `internal/layout` · **Libraries:** stdlib only (`sort`, `strings`,
`regexp`, `unicode`)

The bridge between coordinate-only parsers (PDF, OCR'd images) and the IR. It
knows **nothing** about the source format — it only sees positioned primitive
fragments and images. Stages:

| File | Job |
|---|---|
| `decorations.go` | Match page decoration graphics (rules, highlights) to fragments → mark **underline / strikethrough / highlight** before line building, so styles flow into spans |
| `lines.go` | Group fragments sharing a baseline into **lines**; compute dominant style weighted by character count |
| `blocks.go` | Group lines into blocks; recover reading order & columns |
| `tables.go` | Detect tables: vertically adjacent lines sharing aligned column boundaries (or sliced by shared vertical rules) → `Table` blocks. Synthesizes empty cells, emits **colspans** so merged headers survive. Absorbs wrapped headers, detects line-numbered prose. Bias: *when unsure, leave as prose* — a missed table is recoverable, a false positive is not |
| `classify.go` | Classify blocks: headings (via body-size estimation — the char-weighted mode of font sizes), lists, code, page furniture (headers/footers/page numbers) |
| `engine.go` | Orchestrates the above; assigns confidence scores |

This is where "a big line of 18pt bold text at the top of the page" becomes
`Heading level 1` with a confidence score. Only primitive documents (PDF,
images) go through here; DOCX/XLSX/PPTX/HTML/email skip it entirely.

---

## 8. Text normalization

**Package:** `internal/textnorm` · **Libraries:** `strings` only

Runs on every document so all formats produce clean, search-/RAG-friendly
text:

- Expand typographic **ligatures** (U+FBxx `ﬁ ﬂ ﬀ …`) → component letters
- Fold exotic Unicode spaces → regular space
- Strip zero-width characters and soft-hyphen artifacts

Deterministic; `document.go` walks the IR applying it.

---

## 9. Page rendering — one image per page

**Package:** `internal/render` · **Libraries:** `image`, `image/color`,
`image/png`, `internal/font`

Produces a raster PNG of any IR page regardless of source format:

- **Scanned pages / uploaded images:** return their original raster
  (`Page.Preview`) verbatim.
- **Geometric pages (PDF, OCR'd):** `geometric.go` draws blocks at their true
  bounding-box positions using the embedded bitmap font.
- **Flow pages (DOCX etc., no geometry):** `flow.go` typesets blocks
  top-to-bottom with wrapping, indentation and simple table grids on a
  612×792pt canvas that grows as needed.

Output is a faithful **preview of structure and content** (headings,
paragraphs, lists, tables, images) — not a typographic facsimile.

### Embedded font (`internal/font`)

**Libraries:** `image`, `image/color`, `image/draw`, `strings`

A hand-drawn bitmap glyph set with no external dependency, on a 10-row em grid
(baseline under row 6). Serves **two** consumers: the built-in OCR engine
(glyph classification) and the page renderer (drawing IR text).

---

## 10. Exporters (IR → output)

**Package:** `internal/exporter` · **Libraries:** stdlib only

Every exporter consumes **only** IR and implements:

```go
type Exporter interface { Name() string; ContentType() string; Export(doc, w) error }
```

| Exporter | Package | Output |
|---|---|---|
| Markdown | `exporter/markdown` | AI-native Markdown (headings, tables, lists; escaping handled) |
| HTML | `exporter/html` | Semantic HTML |
| Text | `exporter/text` | Plain text |
| JSON | `exporter/json` | The full IR serialized (the canonical, richest output) |

Adding an output format = implement `Exporter`. Nothing upstream changes.

### Chunker (`internal/chunk`)

**Libraries:** `strings`, `fmt`

Structure-aware RAG chunking, **not** naive fixed windows: never splits inside
a block (except oversized paragraphs, split at sentence boundaries), keeps
tables and list items intact, carries the **heading path as a breadcrumb**,
and records source pages + block IDs so answers ground back to the document.
`Options.MaxChars` defaults to ~2000 chars (~500 tokens), with overlap.

---

## 11. HTTP API

**Package:** `internal/api` · **Libraries:** `net/http` (Go 1.22+ method+path
routing), `log/slog`. Handlers are thin: decode → call manager/exporters →
encode.

| Method & path | Purpose |
|---|---|
| `GET /health` | Liveness |
| `GET /version` | Build version |
| `POST /v1/parse` | Upload a file → full IR (`parseResponse`) |
| `POST /v1/export` | Upload a file → rendered output (`?format=markdown|text|html|json`) |
| `POST /v1/chunk` | Upload a file → RAG chunks |
| `POST /v1/documents` | Parse & **store** for later retrieval |
| `GET /v1/documents` | List stored documents |
| `GET /v1/documents/{id}` | Retrieve stored IR |
| `DELETE /v1/documents/{id}` | Delete |
| `GET /v1/documents/{id}/export?format=…` | Re-export a stored doc |
| `GET /v1/documents/{id}/chunks?max_chars=&overlap=` | Chunk a stored doc |
| `GET /v1/documents/{id}/pages/{page}/image?scale=2` | Rendered page image |
| `GET /` | Built-in drag-&-drop console (`index.html`) |
| `GET /logo.png` | Logo asset |

Middleware (`middleware.go`): request logging, upload size limits, and API-key
auth when enabled.

### Storage (`internal/storage`)

Interface hiding the backing medium. Ships an in-memory bounded store
(`storage/memory`); disk/DB backends implement the same interface without
touching consumers.

---

## 12. Configuration & authentication

### Config (`internal/config`)

**Libraries:** `encoding/json`, `os`, `strconv`, `time`. Precedence:
**defaults < JSON file < environment**. A `.env` loader (`dotenv.go`) reads
`.env` before config, but the real environment always wins.

Key environment variables:

| Var | Meaning |
|---|---|
| `COGNITA_ADDR` | Listen address (`:8080`) |
| `COGNITA_MAX_UPLOAD_MB` | Upload cap |
| `COGNITA_OCR_ENGINE` | `auto` \| `builtin` \| `tesseract` |
| `COGNITA_TESSERACT_PATH` | Path to the tesseract binary |
| `COGNITA_OCR_LANGUAGES` | e.g. `eng`, `eng+deu` |
| `COGNITA_AUTH_ENABLED` | Toggle API-key auth (default on) |
| `COGNITA_MONGO_URI` / `_DB` / `_COLLECTION` | Key store location |
| `COGNITA_CREATE_API_KEY_COMMAND` | Helper command to mint a key (see `.env`) |

### API-key auth (`internal/apikey`)

**Libraries:** interface is dependency-free; the concrete backend
(`apikey/mongostore`) uses `go.mongodb.org/mongo-driver` (`mongo`, `bson`,
`options`).

```go
type Validator interface { Valid(ctx, key) (bool, error) }
```

The API layer depends only on the interface, so the MongoDB driver — the one
and only third-party dependency — is pulled in solely when auth is on. Keys
are minted with **`cmd/genkey`** (`go run ./cmd/genkey -uri … -db cognita
-collection api_keys -label "…"`).

---

## 13. Commands

| Command | Purpose |
|---|---|
| `cmd/server` | Runs the HTTP API. Registers all parsers, wires OCR engine, storage, auth, then serves with graceful shutdown |
| `cmd/genkey` | Mints an API key into the MongoDB key store |

### Running locally

```sh
# No auth, no key store — fastest way to try it:
COGNITA_AUTH_ENABLED=false go run ./cmd/server     # serves on :8080

# Then open http://localhost:8080/ for the console, or:
curl -s -F "file=@report.pdf" http://localhost:8080/v1/parse
```

---

## 14. Cross-cutting principles

- **Zero-dependency engine** — the entire parse/OCR/layout/render path is Go
  stdlib; MongoDB driver only for optional auth.
- **Content-based everything** — format from content, document ID from content
  hash.
- **Determinism** — identical input → byte-identical output. No model in the
  loop unless you add one.
- **IR as the narrow waist** — parsers produce it, everything else consumes
  it; formats and outputs are added at the edges without touching the core.
- **Confidence, not silent guessing** — every recovered structure carries a
  score; explicit facts stay at 1.0.
- **Graceful degradation** — hostile/corrupt inputs return partial results,
  never crashes.

---

## 15. Where to look for what

| I want to understand… | Start here |
|---|---|
| The data model | `internal/ir/doc.go`, `internal/ir/ir.go` |
| The end-to-end flow | `internal/document/manager.go` |
| How PDFs are read | `internal/parser/pdf/pdf.go` → `content.go` → `font.go` |
| How Office files are read | `internal/parser/ooxml`, then `docx`/`xlsx`/`pptx` |
| OCR | `internal/ocr/ocr.go`, `stage.go`, `builtin.go`, `tesseract.go` |
| Structure recovery | `internal/layout/engine.go` |
| Turning IR into output | `internal/exporter/*`, `internal/chunk`, `internal/render` |
| The HTTP surface | `internal/api/api.go`, `handlers.go`, `documents.go` |
| Config & auth | `internal/config`, `internal/apikey` |
```