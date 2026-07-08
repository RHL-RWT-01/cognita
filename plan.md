# Cognita — Next Accuracy Pass (Tier‑1++), grounded in ParseBench run‑4

**Baseline (run‑4, 2026‑07‑05, 2,078 pages):** Overall **38.8** · Tables 35.1 · Charts 8.6 · Content Faithfulness 69.7 · Semantic Formatting 50.0 · Visual Grounding 30.5.

This plan is built by mining the **per‑document evaluation reports** in `x-parsebench/output/cognita/*/_evaluation_report.json` — not from guesses. Every cohort below is a real, counted set of failing documents, so each fix has a measurable target. Fixes are ordered by *(headroom × feasibility in pure Go, no ML)*.

> Honest framing (unchanged): Cognita is the #1 pure‑code, zero‑ML local parser. Charts and handwriting have a hard ceiling without visual/ML understanding; the plan says so where it applies and does **not** promise 85+ everywhere. Realistic target for this pass: **Overall ~42–44**, led by Tables and Semantic Formatting.

---

## Where the points actually leak (run‑4 forensics)

| Dimension | Score | Dominant loss cohort (counted) | Fixable in pure Go? |
|---|---:|---|:--:|
| **Tables** | 35.1 | **125 real tables** with good structure (GRITS‑Con ≥0.6) but **TRM<0.3** → header row / record keying wrong. Plus **103 spurious** prose‑as‑table false positives. 162 docs structurally inconsistent (ragged col counts). | ✅ mostly |
| **Charts** | 8.6 | 452/568 pages score 0. Values usually **exist as page text** (17/20 sampled) but not inside a `<table>`, so the evaluator can't match them. | ⚠️ partial |
| **Content Faith.** | 69.7 | is_header fails **230/274**, is_footer **229/303**, reading‑order <0.3 on **83 docs**, missing‑sentence on 242. | ✅ header/footer/order; ❌ OCR text quality |
| **Sem. Formatting** | 50.0 | code_block **0.00** (unimplemented), strikeout 0.18, latex 0.22, underline 0.36 (n=116), **title/hierarchy 0.40–0.46 (n=402, biggest volume)**, italic 0.44. | ✅ mostly |
| **Visual Ground.** | 30.5 | We emit only **77%** of GT element count → under‑segmentation (132 docs pred<0.55×GT). Classification pass 0.30, localization 0.40. 94 docs AP50=0. | ✅ segmentation & labels |

---

## Workstream 1 — Tables (35.1 → target ~42): fix header/record keying, kill prose‑tables

**Finding A — 125 real tables lose everything at the record layer.** These have GRITS‑Con ≥0.6 (structure/cells matched) but Table‑Record‑Match <0.3. TRM keys records by **column header**; when our header row is wrong or unpromoted, every record scores 0. This is the single biggest table lever — TRM avg is only 0.155 while GRITS‑Con is 0.517.
- **Fix 1.1** Promote the correct header row. Extend `absorbWrappedHeader`/`headerishLine` in `internal/layout/tables.go`: detect header rows by (a) style delta (bold / different font / smaller size than body), (b) non‑numeric cells sitting above numeric columns, (c) unit tokens (`%`, `$`, `USD`, `2024`). Set `HeaderRows` accordingly instead of defaulting the first data row to `<th>`.
- **Fix 1.2** When a table has no detectable header but data columns are stable, emit a header row from column position labels so TRM has stable keys (matches how GT tables are keyed).
- **Fix 1.3** Multi‑row / spanning headers: when 2 stacked short rows precede numeric data, merge them into one header with colspans (the `absorbWrappedHeader` path already exists — widen its trigger; today it only converted 13/56 of the zero‑TRM cohort).
- **Target:** move ≥60 of the 125 from TRM≈0 to TRM≥0.5 → Tables +4–6 pts.

**Finding B — 103 prose‑as‑table false positives.** Two‑column article text (e.g. `table/1653739079_page2`, a Federal Register page) is being rendered as an `<table>`. This both fabricates a wrong table *and* corrupts CF/layout for that page.
- **Fix 1.4** Strengthen the prose guard in `extractTables`: reject a table candidate when (a) cells contain sentence‑like text (avg words/cell high, ends with `.`), (b) only 2 columns with long wrapped text and no numeric/short‑token cells, (c) no vertical rules and no aligned numeric column. This complements the existing `looksTabularSplit` / `isLineNumberedProse` guards.
- **Target:** cut spurious `tables_unmatched_pred` (avg 0.72/doc) roughly in half → fewer 0‑scores, cleaner CF.

**Finding C — 162 structurally inconsistent tables (ragged column counts).** Rows disagree on column count → structural_consistency <0.5 for 162 docs, and GRITS penalizes it.
- **Fix 1.5** After extraction, normalize each table to a rectangular grid: infer the column count from the modal row, then re‑bucket stray cells into the nearest column center (`columnCenters`/`nearestColumn` already exist) and pad missing cells. Reject/repair rows that can't be reconciled instead of emitting jagged rows.

**Ceiling:** 22 docs at GRITS‑Con=0 are mostly scanned/rotated financial tables where OCR word boxes don't reconstruct a grid — bounded by Tesseract, not logic.

---

## Workstream 2 — Semantic Formatting (50.0 → target ~57): implement the missing markers

Ranked by `avg pass × document volume`. Title work is the biggest single lever (n=402).

- **Fix 2.1 — Titles & hierarchy (n=402, avg 0.40–0.46).** Largest volume in the whole dimension. Our doc‑wide `headingTiers` under‑detects and mis‑levels. Improve: cluster heading font sizes into a stable tier ladder per document, use bold+size+numbering (`1.`, `1.1`, `A.`) to assign H1/H2/H3 consistently, and ensure a single dominant top title maps to level‑1 (provider already emits `Title` for level‑1). **This alone can add several points.**
- **Fix 2.2 — Underline (n=116, avg 0.36).** Highest‑volume styling miss. We detect underline from thin rects/stroked lines in the PDF content stream, but recall is low. Widen detection: associate a horizontal rule with the text run directly above it within ~2pt, across fragment splits; also honor `/Underline` annotations already parsed.
- **Fix 2.3 — code_block (avg 0.00, unimplemented).** Detect monospace runs (Courier/Mono font families, or constant‑advance glyph spacing) spanning ≥1 line and emit fenced ```` ``` ```` blocks in markdown + a `code` block type. Small n (5) but currently a guaranteed zero.
- **Fix 2.4 — LaTeX/math (n=32, avg 0.22).** Detect math runs (Symbol/CM‑Math fonts, sub/sup density, operators) and wrap in `$...$`. Partial wins only; full math OCR is out of scope.
- **Fix 2.5 — Strikeout (n=13, avg 0.18) & mark (n=13, avg 0.41).** Low volume; mostly annotation‑driven. Verify `/StrikeOut` + highlight‑annotation → `~~`/`<mark>` mapping fires; cheap correctness pass.
- **Fix 2.6 — Italic (n=155, avg 0.44).** Second‑highest volume. Improve italic recall via `ItalicAngle` threshold tuning and italic‑named font detection (`-It`, `Oblique`); currently under‑firing.

---

## Workstream 3 — Content Faithfulness (69.7 → target ~74): header/footer + reading order

**Finding — structured header/footer detection is the biggest single miss:** is_header fails 230/274 docs, is_footer 229/303. The provider mapping is correct (it copies `header`/`footer` blocks into `page_header_markdown`/`page_footer_markdown`); the failure is **upstream** — Cognita's classifier isn't tagging these blocks as furniture. Example: a patent header line `DE 11 2012 001 017 T5 2013.12.19` was classified as an H1 heading, so it never reached the structured header field.
- **Fix 3.1** Broaden furniture detection in `internal/layout/classify.go`: the top‑band header rule must catch identifier/date/reference lines (patent numbers, `Vol. X No. Y`, running titles) even when they're the visually largest text on an otherwise sparse page. Loosen the "headerSized ≤1.35×body" constraint for top‑band single lines that match furniture patterns.
- **Fix 3.2** Multi‑line structured headers/footers: GT headers are often several lines (title block + date + notice). Group consecutive top‑band / bottom‑band lines into one header/footer section rather than one block each.
- **Fix 3.3 — Reading order (83 docs <0.3).** Order pass rate 0.54 overall. Most failures are multi‑column and wrapped‑table pages where XY‑cut column order is wrong. Audit `segmentRegions` column ordering (left‑to‑right within a band, top‑to‑bottom across bands) and the two‑column prose cases from Workstream 1 (fixing prose‑tables also repairs their order).

**Ceiling:** 11 CF=0 docs are handwriting / multilang‑OCR / dense‑scan — Tesseract‑bound, not logic‑bound.

---

## Workstream 4 — Visual Grounding / Layout (30.5 → target ~35): stop under‑segmenting

**Finding — we emit only 77% of GT element count** (avg 22.0 pred vs 28.4 GT); 132 docs predict <0.55×GT. Under‑segmentation, not over. We merge distinct GT elements (separate paragraphs, list items, captions) into single blocks. Classification pass is also low (0.30).
- **Fix 4.1** Finer block segmentation: split merged text blocks at paragraph boundaries (indent, blank‑line gap, bullet/number markers) so block count approaches GT granularity. The indent‑based paragraph splitter exists in `blocks.go` — make it more aggressive for list items and caption lines.
- **Fix 4.2** Label accuracy (classification 0.30): improve Picture/Table/Section/Text/Caption assignment. Captions (short text directly under a figure/table) and list items are common GT labels we likely emit as generic Text.
- **Fix 4.3** The 55 over‑segmented docs are the opposite problem (tables exploded into many Text boxes, or dense infographics) — Workstream 1's table fixes and a "don't split inside a detected table" guard reduce these.
- **Fix 4.4** Localization (0.40): tighten bbox extents to inked content (trim trailing whitespace/leading indents from block bboxes) so IoU with GT improves at the 0.5–0.75 thresholds where AP is lost.

**Ceiling:** 94 AP50=0 docs include pure‑vector / scanned pages where no element boxes are recoverable without visual layout ML.

---

## Workstream 5 — Charts (8.6 → target ~12–14): assemble printed values into tables

**Finding — the evaluator only reads values inside `<table>`.** 452/568 pages score 0, but on 17/20 sampled zero‑score pages the expected chart values **are present as page text** (data labels on bars/pie slices). The evaluator emits "No tables found in content" / "Value not found in any table" because we output them as prose, not a table. Rules use `relative_tolerance` (median 0.05–0.1) and 2 labels/rule (series + category).
- **Fix 5.1** Chart‑to‑table from printed data labels (**no image understanding required**): when a region is a chart with numeric data labels and category/legend text, assemble a small `<table>` keyed by category × series from the already‑extracted text fragments and their positions. This directly feeds the evaluator's table lookup for the ~40% of charts that print their values.
- **Honest ceiling:** the `need_estimate` tag covers 3,569/4,864 rules — those require reading a bar height against an axis (visual estimation). That is **not** achievable in pure Go and is why Charts cannot approach the leaders without ML. Target is realistic single‑digit gains, not parity.

---

## Sequencing & expected outcome

| Order | Workstream | Effort | Est. dimension gain | Why first |
|---|---|---|---|---|
| 1 | **Tables** — header keying + prose guard + rectangularize | High | +4–6 (→~40) | Largest counted fixable cohort (125+103) |
| 2 | **Sem. Formatting** — titles, underline, code, italic | Medium | +5–7 (→~57) | Many low‑hanging, high‑volume rules (titles n=402) |
| 3 | **Content Faith.** — header/footer + order | Medium | +3–4 (→~73) | 460 header/footer failures, provider already wired |
| 4 | **Visual Ground.** — segment finer + labels | Medium | +3–5 (→~34) | Systematic 77% under‑segmentation |
| 5 | **Charts** — printed‑label tables | High | +3–5 (→~12) | Bounded by ML ceiling; do last |

**Projected Overall: ~42–44** (from 38.8), keeping the "best pure‑code local parser" position and widening the gap over PyMuPDF4LLM (30.9), while staying honest about the ML‑bound ceilings (charts estimation, handwriting, pure‑vector layout).

## Validation protocol
- Fix per workstream on a **held cohort** first: re‑run only the affected `example_id`s (the failing‑doc lists are enumerated in the reports) before a full run — fast iteration, no 3‑min full pass each time.
- Guard against regressions: the 106 tables already ≥0.8 GRITS and the docs already passing header/footer must not drop. Add these as a watch set.
- Full `parse-bench run cognita` only at workstream boundaries. Back up `output/cognita` between runs (as done for run2/run3).
- All Go tests green + `go vet` before each full run.

## Appendix — evidence pointers
- Table forensics: `x-parsebench/output/cognita/table/_evaluation_report.json` (per‑example `table_record_match` metadata → `per_table_details`).
- Prose‑table example: `table/1653739079_page2` (Federal Register 2‑col article rendered as `<table>`).
- Header miss example: `text/text_dense__de` (patent header `DE 11 2012…` emitted as `# H1`, absent from `page_header_markdown`).
- Chart‑value‑present‑but‑no‑table: `chart/2024_Annual_Financial_Review_Upstream_FINAL_p16`, `chart/Digital_News-Report_2022_p20` (values in prose, evaluator finds no table).
- Mining script: `scratchpad/mine.py`.
