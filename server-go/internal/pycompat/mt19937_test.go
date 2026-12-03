package pycompat_test

import (
	"fmt"
	"testing"

	"github.com/bangbang/server-go/internal/pycompat"
)

func TestPythonRandomMT19937Exact(t *testing.T) {
	// Expected prefixes verified against CPython 3.12 random.Random(1002) and random.Random(77).
	r1002 := pycompat.NewPythonRandom(1002, nil)
	want1002 := []string{"0.5209", "0.4213", "0.2209", "0.1303"}
	for i, want := range want1002 {
		got := fmt.Sprintf("%.4f", r1002.Float64())
		if got != want {
			t.Fatalf("seed 1002 draw %d: got %s, want %s", i, got, want)
		}
	}

	r77 := pycompat.NewPythonRandom(77, nil)
	want77 := []string{"0.7991", "0.3259", "0.2405", "0.8226"}
	for i, want := range want77 {
		got := fmt.Sprintf("%.4f", r77.Float64())
		if got != want {
			t.Fatalf("seed 77 draw %d: got %s, want %s", i, got, want)
		}
	}

	rOvr := pycompat.NewPythonRandom(1002, []float64{0.1, 0.9})
	if v := rOvr.Float64(); v != 0.1 {
		t.Fatalf("expected override 0.1, got %v", v)
	}
	if v := rOvr.Float64(); v != 0.9 {
		t.Fatalf("expected override 0.9, got %v", v)
	}
	if got := fmt.Sprintf("%.4f", rOvr.Float64()); got != "0.5209" {
		t.Fatalf("expected underlying MT sequence after overrides, got %s", got)
	}
}
