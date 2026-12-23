package ids_test

import (
	"fmt"
	"testing"

	"github.com/zeyrie/crowzex/pkg/ids"
)

func TestV7IsUniqueAndOrdered(t *testing.T) {
	src := ids.V7{}
	a, b := src.New(), src.New()
	if a == b {
		t.Fatal("two IDs are equal")
	}
	if a[6]>>4 != 7 {
		t.Errorf("version nibble = %d, want 7", a[6]>>4)
	}
	if a.Compare(b) >= 0 {
		t.Errorf("IDs are not time-ordered: %v then %v", a, b)
	}
}

func TestSequence(t *testing.T) {
	var s ids.Sequence
	first, second := s.New(), s.New()
	if got := first.String(); got != "00000000-0000-7000-8000-000000000001" {
		t.Errorf("first = %s", got)
	}
	if got := second.String(); got != "00000000-0000-7000-8000-000000000002" {
		t.Errorf("second = %s", got)
	}
}

func ExampleSequence() {
	var s ids.Sequence
	fmt.Println(s.New())
	// Output: 00000000-0000-7000-8000-000000000001
}
