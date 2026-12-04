package uuidv7_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"simulsys/internal/shared/uuidv7"
)

func TestNewAt_VersionVariantAndMonotonicOrder(t *testing.T) {
	t1 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Millisecond)

	id1 := uuidv7.NewAt(t1)
	id2 := uuidv7.NewAt(t1)
	id3 := uuidv7.NewAt(t2)

	for _, id := range []uuid.UUID{id1, id2, id3} {
		if id.Version() != 7 {
			t.Fatalf("expected UUID version 7, got %d (%s)", id.Version(), id)
		}
		if id.Variant() != uuid.RFC4122 {
			t.Fatalf("expected RFC4122 variant, got %v (%s)", id.Variant(), id)
		}
	}

	if id1 == id2 {
		t.Fatalf("expected unique UUIDs at same timestamp, got %s", id1)
	}
	if id1.String() >= id3.String() {
		t.Fatalf("expected chronological lexicographical order: %s < %s", id1, id3)
	}
}
