package battle

import (
	"testing"

	"github.com/bangbang/server-go/internal/protocol"
)

func TestRollPvPCrystalDrop(t *testing.T) {
	seq := func(vals ...int) func(int) int {
		i := 0
		return func(int) int {
			v := vals[i]
			i++
			return v
		}
	}

	if _, ok := rollPvPCrystalDrop(seq(20)); ok {
		t.Fatal("expected no drop when roll >= 20")
	}
	if _, ok := rollPvPCrystalDrop(seq(99)); ok {
		t.Fatal("expected no drop when roll == 99")
	}

	// Roll 19 (<20) -> drop; 0 -> 3000148; 30 (>=30) -> count 1.
	got, ok := rollPvPCrystalDrop(seq(19, 0, 30))
	if !ok || got.TemplateID != 3000148 || got.Count != 1 {
		t.Fatalf("got (%+v, %v), want (3000148 x1, true)", got, ok)
	}

	// Roll 0 (<20) -> drop; 1 -> 3000147; 29 (<30) -> count 2.
	got, ok = rollPvPCrystalDrop(seq(0, 1, 29))
	if !ok || got.TemplateID != 3000147 || got.Count != 2 {
		t.Fatalf("got (%+v, %v), want (3000147 x2, true)", got, ok)
	}
}

func TestPopulatePvPRewardsWin(t *testing.T) {
	r := populatePvPRewards(2, false, true, 3, 2, MatchReward{Gold: 10, Silver: 120})
	if r.Gold != 0 {
		t.Fatalf("Gold = %d, want 0", r.Gold)
	}
	if r.Silver != 5000 {
		t.Fatalf("Silver = %d, want 5000", r.Silver)
	}
	if r.CharExp != 360+3*20+2*10 {
		t.Fatalf("CharExp = %d, want %d", r.CharExp, 360+3*20+2*10)
	}
	if r.TankExp != 0 {
		t.Fatalf("TankExp = %d, want 0", r.TankExp)
	}
	if r.PvPCoin != 0 {
		t.Fatalf("PvPCoin = %d, want 0", r.PvPCoin)
	}
	if len(r.Items) < 2 || r.Items[0] != (protocol.AwardEntry{TemplateID: 3000051, Count: 100}) || r.Items[1] != (protocol.AwardEntry{TemplateID: 3000001, Count: 100}) {
		t.Fatalf("fixed items mismatch: %+v", r.Items)
	}
	if len(r.Items) == 3 {
		d := r.Items[2]
		if (d.TemplateID != 3000148 && d.TemplateID != 3000147) || (d.Count != 1 && d.Count != 2) {
			t.Fatalf("unexpected crystal drop: %+v", d)
		}
	} else if len(r.Items) != 2 {
		t.Fatalf("unexpected items len %d: %+v", len(r.Items), r.Items)
	}
}

func TestPopulatePvPRewardsLoss(t *testing.T) {
	r := populatePvPRewards(2, false, false, 3, 2, MatchReward{Gold: 10, Silver: 50})
	if r.Gold != 0 {
		t.Fatalf("Gold = %d, want 0", r.Gold)
	}
	if r.Silver != 2500 {
		t.Fatalf("Silver = %d, want 2500", r.Silver)
	}
	if r.CharExp != 180+3*10+2*5 {
		t.Fatalf("CharExp = %d, want %d", r.CharExp, 180+3*10+2*5)
	}
	if r.TankExp != 0 {
		t.Fatalf("TankExp = %d, want 0", r.TankExp)
	}
	if r.PvPCoin != 0 {
		t.Fatalf("PvPCoin = %d, want 0", r.PvPCoin)
	}
	if len(r.Items) != 2 || r.Items[0] != (protocol.AwardEntry{TemplateID: 3000051, Count: 50}) || r.Items[1] != (protocol.AwardEntry{TemplateID: 3000001, Count: 50}) {
		t.Fatalf("loss items mismatch: %+v", r.Items)
	}
}
