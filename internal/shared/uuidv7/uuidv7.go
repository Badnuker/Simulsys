package uuidv7

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"time"

	"github.com/google/uuid"
)

// New returns an RFC 9562 UUIDv7 using the current UTC time.
func New() uuid.UUID {
	return NewAt(time.Now().UTC())
}

// NewAt returns an RFC 9562 UUIDv7 encoding the given timestamp (milliseconds since Unix epoch).
func NewAt(t time.Time) uuid.UUID {
	var id uuid.UUID
	if _, err := io.ReadFull(rand.Reader, id[:]); err != nil {
		panic("uuidv7: crypto/rand read failed: " + err.Error())
	}

	ms := uint64(t.UTC().UnixMilli())
	var tsBuf [8]byte
	binary.BigEndian.PutUint64(tsBuf[:], ms)
	copy(id[0:6], tsBuf[2:8])

	// Set version to 7 (0111) in the high 4 bits of byte 6.
	id[6] = (id[6] & 0x0f) | 0x70
	// Set variant to RFC 4122 (10xx) in the high 2 bits of byte 8.
	id[8] = (id[8] & 0x3f) | 0x80

	return id
}
