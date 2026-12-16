package media

import (
	"reflect"
	"testing"
)

func TestSampleIndexBudget(t *testing.T) {
	if n := reflect.TypeFor[Sample]().Size(); n > SampleIndexBytes {
		t.Fatalf("index entry size %d exceeds cache accounting", n)
	}
	if n := 3_321_000 * SampleIndexBytes; n > 256<<20 {
		t.Fatalf("12 hour index is %d bytes", n)
	}
}
