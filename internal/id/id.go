// Package id creates RFC 4122 version 4 UUIDs without pulling in a dependency
// and checks ids that come from the server.
package id

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
)

var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// Safe reports whether s looks like a session id: no whitespace, control
// characters or shell syntax, and no leading dash that would read as a flag.
func Safe(s string) bool {
	return safeID.MatchString(s)
}

// New returns a random UUID v4 string.
func New() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails since Go 1.24
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80

	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	hex.Encode(out[9:13], b[4:6])
	hex.Encode(out[14:18], b[6:8])
	hex.Encode(out[19:23], b[8:10])
	hex.Encode(out[24:36], b[10:16])
	out[8], out[13], out[18], out[23] = '-', '-', '-', '-'
	return string(out[:])
}
