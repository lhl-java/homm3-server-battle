package ai

import (
	"math"
	"math/rand"
	"time"
)

// Constants locked by AGENTS.md & DESIGN_BLUEPRINT.md for humanlike 20Hz Fast Brain.
const (
	TargetInertiaDuration = 1000 * time.Millisecond // ~1.0s target selection inertia
	HazardReactionDelay   = 400 * time.Millisecond  // 0.4s human delay before stepping out of persistent AoE
	LeadJitterMaxDeg      = 7.0                     // ±7° ranged lead aim jitter
	FeintExposedDuration  = 1200 * time.Millisecond // 1.2s vulnerable window after baited feint miss
	FeintPunishCritBonus  = 0.35                    // +35% crit damage when player punishes exposed feint
)

type Personality string

const (
	PersonalityBalanced  Personality = "balanced"
	PersonalityFlanker   Personality = "flanker"
	PersonalityKiter     Personality = "kiter"
	PersonalityDisruptor Personality = "disruptor"
	PersonalityFeinter   Personality = "feinter"
)

type FSMState string

const (
	StateAdvance         FSMState = "advance"
	StateFlankArc        FSMState = "flank_arc"
	StateKiteRetreat     FSMState = "kite_retreat"
	StateInterruptRescue FSMState = "interrupt_rescue"
	StateEvadeHazard     FSMState = "evade_hazard"
	StateFeintLunge      FSMState = "feint_lunge"
	StateExposedPunish   FSMState = "exposed_punish"
)

type Vec2 struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

type TargetSnapshot struct {
	UnitID         string  `json:"unit_id"`
	Pos            Vec2    `json:"pos"`
	Vel            Vec2    `json:"vel"`
	HPRatio        float64 `json:"hp_ratio"`
	Alive          bool    `json:"alive"`
	IsRescuing     bool    `json:"is_rescuing"`
	DashOnCooldown bool    `json:"dash_on_cooldown"`
	IsRanged       bool    `json:"is_ranged"`
}

type HazardZone struct {
	ID     string  `json:"id"`
	Center Vec2    `json:"center"`
	Radius float64 `json:"radius"`
}

type FastBrainAgent struct {
	UnitID            string      `json:"unit_id"`
	IsRanged          bool        `json:"is_ranged"`
	Personality       Personality `json:"personality"`
	FeintFreq         float64     `json:"feint_freq"`
	Pos               Vec2        `json:"pos"`
	State             FSMState    `json:"state"`
	CurrentTargetID   string      `json:"current_target_id"`
	TargetLockUntil   time.Time   `json:"target_lock_until"`
	HazardEnteredAt   time.Time   `json:"hazard_entered_at"`
	InHazardID        string      `json:"in_hazard_id"`
	ExposedUntil      time.Time   `json:"exposed_until"`
	LastFeintAt       time.Time   `json:"last_feint_at"`
}

type FastDecision struct {
	State          FSMState `json:"state"`
	TargetID       string   `json:"target_id"`
	MoveDir        Vec2     `json:"move_dir"`
	AimAngleDeg    float64  `json:"aim_angle_deg"`
	FireProjectile bool     `json:"fire_projectile"`
	IsExposed      bool     `json:"is_exposed"`
	CritBonusTaken float64  `json:"crit_bonus_taken"`
}

// Tick20Hz executes one 50ms Utility AI + Micro-FSM decision step.
func (a *FastBrainAgent) Tick20Hz(now time.Time, targets []TargetSnapshot, hazards []HazardZone, macroDirective *MacroDirective, rng *rand.Rand) FastDecision {
	if rng == nil {
		rng = rand.New(rand.NewSource(now.UnixNano()))
	}

	// 1. If in 1.2s vulnerable exposed state after a baited feint, stay punishable (+35% crit taken).
	if now.Before(a.ExposedUntil) {
		a.State = StateExposedPunish
		return FastDecision{
			State:          StateExposedPunish,
			TargetID:       a.CurrentTargetID,
			IsExposed:      true,
			CritBonusTaken: FeintPunishCritBonus,
		}
	}

	// 2. Check persistent AoE hazard overlap with 0.4s human reaction delay.
	var activeHazard *HazardZone
	for i := range hazards {
		h := &hazards[i]
		if dist(a.Pos, h.Center) <= h.Radius {
			activeHazard = h
			break
		}
	}
	if activeHazard != nil {
		if a.InHazardID != activeHazard.ID {
			a.InHazardID = activeHazard.ID
			a.HazardEnteredAt = now
		}
		if now.Sub(a.HazardEnteredAt) >= HazardReactionDelay {
			a.State = StateEvadeHazard
			away := normalize(Vec2{X: a.Pos.X - activeHazard.Center.X, Y: a.Pos.Y - activeHazard.Center.Y})
			if away.X == 0 && away.Y == 0 {
				away = Vec2{X: 1, Y: 0}
			}
			return FastDecision{
				State:    StateEvadeHazard,
				TargetID: a.CurrentTargetID,
				MoveDir:  away,
			}
		}
	} else {
		a.InHazardID = ""
		a.HazardEnteredAt = time.Time{}
	}

	// 3. Target selection with ~1.0s inertia (unless current target died or rescue interrupt overrides).
	chosen := a.selectTarget(now, targets, macroDirective)
	if chosen == nil {
		a.State = StateAdvance
		return FastDecision{State: StateAdvance}
	}
	a.CurrentTargetID = chosen.UnitID

	toTarget := Vec2{X: chosen.Pos.X - a.Pos.X, Y: chosen.Pos.Y - a.Pos.Y}
	d := math.Hypot(toTarget.X, toTarget.Y)
	dir := normalize(toTarget)

	// 4. Micro-FSM behavior selection.
	if chosen.IsRescuing {
		a.State = StateInterruptRescue
		return a.buildAttackDecision(chosen, dir, true, rng)
	}

	// Ranged kiting: backstep if target closes within 4.5 units.
	if a.IsRanged && (d < 4.5 || a.Personality == PersonalityKiter) {
		if d < 4.5 {
			a.State = StateKiteRetreat
			retreat := Vec2{X: -dir.X, Y: -dir.Y}
			return a.buildAttackDecision(chosen, retreat, true, rng)
		}
	}

	// Feint lunge opportunity for melee / feinter personality.
	if !a.IsRanged && d >= 2.0 && d <= 4.0 && a.FeintFreq > 0 && now.Sub(a.LastFeintAt) >= 4*time.Second {
		threshold := a.FeintFreq * 0.12
		if a.Personality == PersonalityFeinter {
			threshold *= 1.8
		}
		if rng.Float64() < threshold {
			a.State = StateFeintLunge
			a.LastFeintAt = now
			return FastDecision{
				State:    StateFeintLunge,
				TargetID: chosen.UnitID,
				MoveDir:  dir,
			}
		}
	}

	// Melee curved flank arc around frontline toward ranged/low-HP targets.
	if !a.IsRanged && (a.Personality == PersonalityFlanker || chosen.IsRanged) && d > 1.8 {
		a.State = StateFlankArc
		// Blend forward vector with perpendicular flank curve.
		perp := Vec2{X: -dir.Y, Y: dir.X}
		curved := normalize(Vec2{X: dir.X*0.72 + perp.X*0.69, Y: dir.Y*0.72 + perp.Y*0.69})
		return FastDecision{
			State:    StateFlankArc,
			TargetID: chosen.UnitID,
			MoveDir:  curved,
		}
	}

	a.State = StateAdvance
	return a.buildAttackDecision(chosen, dir, a.IsRanged && d <= 9.0, rng)
}

// OnFeintMiss transitions the agent into the 1.2s vulnerable exposed punish state (+35% crit taken).
func (a *FastBrainAgent) OnFeintMiss(now time.Time) {
	a.State = StateExposedPunish
	a.ExposedUntil = now.Add(FeintExposedDuration)
}

func (a *FastBrainAgent) IsExposed(now time.Time) bool {
	return now.Before(a.ExposedUntil)
}

func (a *FastBrainAgent) selectTarget(now time.Time, targets []TargetSnapshot, macro *MacroDirective) *TargetSnapshot {
	var current *TargetSnapshot
	for i := range targets {
		if targets[i].Alive && targets[i].UnitID == a.CurrentTargetID {
			current = &targets[i]
			break
		}
	}

	// Always allow immediate rescue interruption regardless of inertia.
	for i := range targets {
		if targets[i].Alive && targets[i].IsRescuing {
			a.TargetLockUntil = now.Add(TargetInertiaDuration)
			return &targets[i]
		}
	}

	// Respect ~1.0s target selection inertia while current target is alive.
	if current != nil && now.Before(a.TargetLockUntil) {
		return current
	}

	var best *TargetSnapshot
	bestScore := -1e9
	for i := range targets {
		t := &targets[i]
		if !t.Alive {
			continue
		}
		d := dist(a.Pos, t.Pos)
		score := 100.0 - d*6.0
		score += (1.0 - t.HPRatio) * 45.0 // Focus low HP
		if t.DashOnCooldown {
			score += 22.0 // Punish targets that just spent mobility
		}
		if t.IsRanged && a.Personality == PersonalityFlanker {
			score += 20.0
		}
		if a.Personality == PersonalityDisruptor && t.DashOnCooldown {
			score += 15.0
		}
		if macro != nil && macro.FocusTargetID == t.UnitID {
			score += 28.0
		}
		if score > bestScore {
			bestScore = score
			best = t
		}
	}
	if best != nil && best.UnitID != a.CurrentTargetID {
		a.TargetLockUntil = now.Add(TargetInertiaDuration)
	}
	return best
}

func (a *FastBrainAgent) buildAttackDecision(t *TargetSnapshot, moveDir Vec2, fire bool, rng *rand.Rand) FastDecision {
	// Lead prediction + ±7° human aim jitter.
	leadPos := Vec2{X: t.Pos.X + t.Vel.X*0.35, Y: t.Pos.Y + t.Vel.Y*0.35}
	baseAngle := math.Atan2(leadPos.Y-a.Pos.Y, leadPos.X-a.Pos.X) * 180.0 / math.Pi
	jitter := (rng.Float64()*2.0 - 1.0) * LeadJitterMaxDeg
	return FastDecision{
		State:          a.State,
		TargetID:       t.UnitID,
		MoveDir:        moveDir,
		AimAngleDeg:    baseAngle + jitter,
		FireProjectile: fire,
	}
}

func dist(a, b Vec2) float64 {
	return math.Hypot(a.X-b.X, a.Y-b.Y)
}

func normalize(v Vec2) Vec2 {
	m := math.Hypot(v.X, v.Y)
	if m < 1e-6 {
		return Vec2{}
	}
	return Vec2{X: v.X / m, Y: v.Y / m}
}
