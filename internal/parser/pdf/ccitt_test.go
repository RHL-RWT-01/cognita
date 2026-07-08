package pdf

import (
	"encoding/hex"
	"testing"
)

// ground-truth 64x24 bitmap and the Group 4 (T.6) strip that encodes it,
// produced by Pillow's group4 TIFF encoder. This pins the decoder to a
// byte-exact reference so table or algorithm regressions are caught.
//
// g4Rows shows the VISUAL bitmap ('1' = a visually black pixel). The reference
// TIFF is written with PhotometricInterpretation=1 (BlackIsZero), which
// inverts the fax codec's white/black convention relative to visual pixels:
// the T.6 codec treats the first run of every line as "white", and here that
// maps to visually black. The raw ccittDecoder emits codec-sense bits (bit 1 =
// codec black), so a decoder bit of 1 corresponds to a VISUALLY WHITE pixel.
// (At the PDF level, decodeCCITT resolves this polarity via BlackIs1/Decode.)
const g4Hex = "9705aa287ec8e057b2382cec8e0b1b23c44035ec8ffb23af7effe191c14b647065d91c193647057d91c15b647055d91c1536470dbd91c36b64706dd91c1b2230010010"

var g4Rows = []string{
	"1111111111111111111111111111111111111111111111111111111111111111",
	"1100000000000000000000000000000000000000000000000000000000000001",
	"1010000000000000000000000000000000000000000000000000000000000001",
	"1001000000000000000000000000000000000000000000000000000000000001",
	"1000100000000000000000000000000000000000000000000000000000000001",
	"1000010000000000000000000000000000000000000000000000000000000001",
	"1000001000111111111111111111110000000000000000000000000000000001",
	"1000000100111111111111111111110000000000000000000000000000000001",
	"1000000010111111111111111111110000000000000000000000000000000001",
	"1000000001111111111111111111110000000000000000000000000000000001",
	"1000000000111111111111111111110000000000000000000000000000000001",
	"1000000000111111111111111111110000000000000000000000000000000001",
	"1000000000001000000000000000000000000000000000000000000000000001",
	"1000000000000100000000000000000000000000000000000000000000000001",
	"1000000000000010000000000000000000000000000000000000000000000001",
	"1000000000000001000000000000000000000000000000000000000000000001",
	"1000000000000000100000000000000000000000000000000000000000000001",
	"1000000000000000010000000000000000000000000000000000000000000001",
	"1000000000000000001000000000000000000000000000000000000000000001",
	"1000000000000000000100000000000000000000000000000000000000000001",
	"1000000000000000000010000000000000000000000000000000000000000001",
	"1000000000000000000001000000000000000000000000000000000000000001",
	"1000000000000000000000100000000000000000000000000000000000000001",
	"1111111111111111111111111111111111111111111111111111111111111111",
}

func TestCCITTGroup4Decode(t *testing.T) {
	raw, err := hex.DecodeString(g4Hex)
	if err != nil {
		t.Fatal(err)
	}
	const w, h = 64, 24
	dec := &ccittDecoder{br: &bitReader{data: raw}, columns: w, rows: h, twoD: true}
	pix := dec.decode()
	rowLen := (w + 7) / 8
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			bit := pix[y*rowLen+x/8] >> (7 - uint(x%8)) & 1
			// Codec bit 1 (codec black) == visually white, per the BlackIsZero
			// polarity note above.
			wantCodecBlack := g4Rows[y][x] == '0'
			if (bit == 1) != wantCodecBlack {
				t.Fatalf("pixel (%d,%d): got codecBlack=%v want codecBlack=%v", x, y, bit == 1, wantCodecBlack)
			}
		}
	}
}

func TestCCITTWhiteAndBlackTablesComplete(t *testing.T) {
	// Every terminating run 0-63 must be decodable for both colours.
	for run := 0; run < 64; run++ {
		if !hasRun(whiteCodes, run) {
			t.Errorf("white table missing terminating run %d", run)
		}
		if !hasRun(blackCodes, run) {
			t.Errorf("black table missing terminating run %d", run)
		}
	}
}

func hasRun(m map[uint32]int, run int) bool {
	for _, v := range m {
		if v == run {
			return true
		}
	}
	return false
}
