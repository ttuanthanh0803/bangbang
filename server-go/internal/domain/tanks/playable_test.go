package tanks_test

import (
	"testing"

	"github.com/bangbang/server-go/internal/domain/tanks"
)

func TestPlayableTanksCountAndM2Coverage(t *testing.T) {
	if len(tanks.PlayableTanks) != 91 {
		t.Fatalf("len(PlayableTanks) = %d, want 91", len(tanks.PlayableTanks))
	}

	prev := 0
	for _, spec := range tanks.PlayableTanks {
		if spec.ID <= prev {
			t.Fatalf("PlayableTanks not strictly sorted at %d <= %d", spec.ID, prev)
		}
		prev = spec.ID
		if !tanks.IsPlayableTank(spec.ID) {
			t.Fatalf("IsPlayableTank(%d) = false", spec.ID)
		}
		if spec.Module == "" || spec.ClassName == "" {
			t.Fatalf("empty metadata for %+v", spec)
		}
	}

	m2Sample := []int{
		10000001, // IronMan
		10000019, // Gundam
		10000048, // Assassin
		10000052, // Pumpkin
		10000054, // Noel
		10000055, // Kakashi
		10000056, // QuanVu
		10000079, // ThuyTinh
		10000100, // Panther
		10000110, // Aquaman
	}
	for _, id := range m2Sample {
		if !tanks.IsPlayableTank(id) {
			t.Fatalf("expected M2 tank %d to be playable", id)
		}
	}
	if tanks.IsPlayableTank(99999999) {
		t.Fatal("nonexistent tank ID reported playable")
	}
}
