package bots

import (
	"github.com/bangbang/server-go/internal/domain/arena"
	"github.com/bangbang/server-go/internal/domain/geometry"
	"github.com/bangbang/server-go/internal/pycompat"
	"github.com/cockroachdb/apd/v3"
)

var (
	guildHealThreshold   = mustGuildDec(".80")
	guildShieldThreshold = mustGuildDec(".72")
)

func mustGuildDec(s string) *apd.Decimal {
	d, _, err := apd.NewFromString(s)
	if err != nil {
		panic(err)
	}
	return d
}

// guildBusyChecker allows tank behaviors to expose channel/ready/hook/leap busy states without package cycles.
type guildBusyChecker interface {
	IsGuildBusy() bool
}

type channelChecker interface {
	IsChanneling() bool
}

// GuildBusy reports whether actor is mid-action or in a native follow-up/recast window
// matching Python bot_guild_ai.busy.
func GuildBusy(a *arena.Arena, actor *arena.TankActor, nowMS int64) bool {
	if actor == nil {
		return false
	}
	if actor.ForcedUntil.Active && nowMS < actor.ForcedUntil.AtMS {
		return true
	}
	if actor.DashID != 0 ||
		actor.DraculaRitualActive ||
		actor.CaoCaoHostageOwnerID != 0 ||
		actor.NoelBoxID != 0 ||
		actor.DoraTravel != 0 {
		return true
	}
	if chk, ok := actor.Behavior.(guildBusyChecker); ok && chk.IsGuildBusy() {
		return true
	}
	if chk, ok := actor.Behavior.(channelChecker); ok && chk.IsChanneling() {
		return true
	}
	// A borrowed kit or a pending native follow-up retains its own policy (bot_ai05..19).
	prof := ProfileForTank(actor.TankID)
	if prof >= ProfileAI05 && prof <= ProfileAI19 {
		for _, slot := range []int{1, 2, 10} {
			if IsRecastSlot(a, actor, slot, nowMS) {
				return true
			}
		}
	}
	return false
}

// GuildDecide evaluates and optionally casts a bot's Guild active skill (slot 4)
// on delayed observations, matching Python bot_guild_ai.decide.
func GuildDecide(a *arena.Arena, actor *arena.TankActor, brain *Brain, seen []ContactSample, nowMS int64) bool {
	if a == nil || actor == nil || actor.Loadout == nil || actor.Loadout.BotLoadoutVersion <= 0 || actor.Guild == nil || !actor.Guild.Eligible {
		return false
	}
	item, ok := actor.Guild.Build.Active()
	if !ok || !actor.Alive || actor.InStasis(nowMS) || a.Finished() || nowMS < a.IntroUntilMS() {
		return false
	}
	if actor.Guild.ReadyAt.Active && nowMS < actor.Guild.ReadyAt.AtMS {
		return false
	}
	if GuildBusy(a, actor, nowMS) {
		return false
	}
	// Avoid exposing a stealth approach by firing an unrelated active skill.
	if actor.IsUntargetable(a, nowMS) || actor.HasBuff(510501, nowMS) {
		return false
	}

	pos := actor.PositionAt(nowMS)
	visible := make([]ContactSample, 0, len(seen))
	for _, s := range seen {
		obsAt := nowMS
		if s.ObservedAt.Active {
			obsAt = s.ObservedAt.AtMS
		}
		if nowMS-obsAt > 750 || s.Structure || s.Barrier {
			continue
		}
		if geometry.Dist(pos, s.Pos) > 600 {
			continue
		}
		if a.Map != nil {
			if _, wallHit := a.Map.WallContact(pos, s.Pos, 0, nil, false); wallHit {
				continue
			}
		}
		visible = append(visible, s)
	}

	use := false
	switch item.Group {
	case 1100:
		allies := arena.GuildNearby(a, actor, 192, nowMS, true, true)
		for _, ally := range allies {
			if ally == nil || ally.HP == nil || ally.MaxHP == nil || ally.MaxHP.Sign() <= 0 {
				continue
			}
			var threshold apd.Decimal
			_ = pycompat.NewDecimalContext().Mul(&threshold, ally.MaxHP, guildHealThreshold)
			if ally.HP.Cmp(&threshold) <= 0 {
				use = true
				break
			}
		}
	case 1500:
		threatened := brain != nil && len(brain.Bullets) > 0
		if !threatened {
			for _, s := range visible {
				if geometry.Dist(pos, s.Pos) <= 480 {
					threatened = true
					break
				}
			}
		}
		if threatened && len(actor.Shields) == 0 && actor.HP != nil && actor.MaxHP != nil && actor.MaxHP.Sign() > 0 {
			var threshold apd.Decimal
			_ = pycompat.NewDecimalContext().Mul(&threshold, actor.MaxHP, guildShieldThreshold)
			use = actor.HP.Cmp(&threshold) <= 0
		}
	case 1800, 2600:
		reach := int(statFireRange(actor))
		if reach < 192 {
			reach = 192
		}
		if reach > 600 {
			reach = 600
		}
		for _, s := range visible {
			if geometry.Dist(pos, s.Pos) <= float64(reach) {
				use = true
				break
			}
		}
		if item.Group == 1800 {
			use = use && actor.CooldownEnd(0) <= nowMS+500
		}
	case 3100:
		for _, s := range visible {
			if !s.Objective && !s.Robo && s.HP <= 0.35 && geometry.Dist(pos, s.Pos) <= 180 {
				use = true
				break
			}
		}
	case 3300:
		var refill int64
		if actor.Cooldowns != nil {
			if cs, has := actor.Cooldowns.Get(1); has && cs != nil && (cs.Charges != nil || cs.NextCharge.Active) {
				if cs.NextCharge.Active {
					refill = cs.NextCharge.AtMS
				}
			} else {
				refill = actor.CooldownEnd(1)
			}
		}
		use = len(visible) > 0 && refill >= nowMS+3500
	}
	if !use {
		return false
	}
	return Perform(a, actor, 4, pos, 0, nowMS)
}
