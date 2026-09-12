package jobs

import (
	"crypto/rand"
	"encoding/hex"
	"time"
)

// newID returns a random 32-hex-character job id. On the vanishingly rare read
// failure it falls back to a timestamp so an id is always produced.
func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "t" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(b[:])
}
