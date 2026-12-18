package game

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"sync"
	"time"

	"github.com/lhl-java/homm3-server-battle/internal/ai"
)

const (
	GridWidth  = 11
	GridHeight = 7
)

type Element string

const (
	ElemMetal Element = "metal"
	ElemWood  Element = "wood"
	ElemEarth Element = "earth"
	ElemWater Element = "water"
	ElemFire  Element = "fire"
)

type HexUnit struct {
	UnitID         string  `json:"unit_id"`
	OwnerID        string  `json:"owner_id"`
	Team           int     `json:"team"` // 1 = players, 2 = PVE/opponents
	Name           string  `json:"name"`
	Faction        string  `json:"faction"`
	Tier           int     `json:"tier"`
	Element        Element `json:"element"`
	IsRanged       bool    `json:"is_ranged"`
	Q              int     `json:"q"`
	R              int     `json:"r"`
	HP             int     `json:"hp"`
	MaxHP          int     `json:"max_hp"`
	Attack         int     `json:"attack"`
	Defense        int     `json:"defense"`
	ResistPct      float64 `json:"resist_pct"` // Hard-capped at 0.75
	CritRate       float64 `json:"crit_rate"`
	Alive          bool    `json:"alive"`
	IsRescuing     bool    `json:"is_rescuing"`
	DashOnCooldown bool    `json:"dash_on_cooldown"`
	ExposedUntilMs int64   `json:"exposed_until_ms"`
	LastElementHit Element `json:"last_element_hit,omitempty"`
	CosmeticSkin   string  `json:"cosmetic_skin,omitempty"`
}

type LevelChoice struct {
	SkillID string `json:"skill_id"`
	Name    string `json:"name"`
	Branch  string `json:"branch"`
}

type CurioItem struct {
	ItemID  string `json:"item_id"`
	Name    string `json:"name"`
	Cost    int    `json:"cost"`
	Effect  string `json:"effect"`
}

type BattleEvent struct {
	Type    string `json:"type"`
	ActorID string `json:"actor_id"`
	Target  string `json:"target,omitempty"`
	Value   int    `json:"value,omitempty"`
	Detail  string `json:"detail"`
}

// RoomSnapshot uses flat arrays strictly compatible with Unity JsonUtility.
type RoomSnapshot struct {
	RoomID          string             `json:"room_id"`
	MatchID         string             `json:"match_id"`
	Mode            string             `json:"mode"`
	TemplateCode    string             `json:"template_code,omitempty"`
	Round           int                `json:"round"`
	Phase           string             `json:"phase"` // overworld_sync | hex_combat | settled
	FeverStreak     int                `json:"fever_streak"`
	FeverRoundsLeft int                `json:"fever_rounds_left"`
	FeverTriggers   int                `json:"fever_triggers"`
	MatchGold       int                `json:"match_gold"`
	HostDLCIDs      []string           `json:"host_dlc_ids"`
	Units           []HexUnit          `json:"units"`
	Hazards         []ai.HazardZone    `json:"hazards"`
	LevelChoices    []LevelChoice      `json:"level_choices"`
	BanishedSkills  []string           `json:"banished_skills"`
	RerollsLeft     int                `json:"rerolls_left"`
	CurioShop       []CurioItem        `json:"curio_shop"`
	MacroDirective  ai.MacroDirective  `json:"macro_directive"`
	RecentEvents    []BattleEvent      `json:"recent_events"`
}

type ClientAction struct {
	Type      string `json:"type"` // move | attack | skill_combo | banish | reroll | skip_upgrade | buy_curio | altar_sacrifice | feint_punish | settle_debug
	UnitID    string `json:"unit_id,omitempty"`
	TargetID  string `json:"target_id,omitempty"`
	Q         int    `json:"q,omitempty"`
	R         int    `json:"r,omitempty"`
	SkillID   string `json:"skill_id,omitempty"`
	ItemID    string `json:"item_id,omitempty"`
	ComboElem string `json:"combo_elem,omitempty"`
}

type Room struct {
	mu          sync.Mutex
	snap        RoomSnapshot
	players     map[string]bool
	aiAgents    map[string]*ai.FastBrainAgent
	slowBrain   *ai.SlowBrain
	enableLLM   bool
	rng         *rand.Rand
	startedAt   time.Time
	settledOnce bool
}

var defaultSkillPool = []LevelChoice{
	{SkillID: "sk_sword_array", Name: "太乙剑阵", Branch: "metal"},
	{SkillID: "sk_phoenix_fire", Name: "离火丹炉", Branch: "fire"},
	{SkillID: "sk_jade_shield", Name: "沧溟玉盾", Branch: "water"},
	{SkillID: "sk_fortune_coin", Name: "聚宝金钱雨", Branch: "earth"},
	{SkillID: "sk_wind_step", Name: "御风缩地", Branch: "wood"},
	{SkillID: "sk_thunder_link", Name: "九霄引雷", Branch: "metal"},
}

func NewRoom(roomID, mode, templateCode string, hostDLCIDs []string, slowBrain *ai.SlowBrain) *Room {
	now := time.Now()
	r := &Room{
		players:   make(map[string]bool),
		aiAgents:  make(map[string]*ai.FastBrainAgent),
		slowBrain: slowBrain,
		enableLLM: true,
		rng:       rand.New(rand.NewSource(now.UnixNano())),
		startedAt: now,
		snap: RoomSnapshot{
			RoomID:       roomID,
			MatchID:      fmt.Sprintf("match_%s_%d", roomID, now.Unix()),
			Mode:         mode,
			TemplateCode: templateCode,
			Round:        1,
			Phase:        "hex_combat",
			MatchGold:    300,
			HostDLCIDs:   append([]string(nil), hostDLCIDs...),
			Units:        []HexUnit{},
			Hazards: []ai.HazardZone{
				{ID: "hz_fire_1", Center: ai.Vec2{X: 5, Y: 3}, Radius: 1.5},
			},
			LevelChoices:   defaultSkillPool[:3],
			BanishedSkills: []string{},
			RerollsLeft:    1,
			CurioShop: []CurioItem{
				{ItemID: "curio_crit_scroll", Name: "招财暴击符（当局有效）", Cost: 120, Effect: "+15% crit"},
				{ItemID: "curio_heal_gourd", Name: "回春玉葫芦（当局有效）", Cost: 100, Effect: "heal 35% HP"},
			},
			RecentEvents: []BattleEvent{},
		},
	}
	// Spawn default PVE enemy boss + archer squad on right side of 11x7 hex grid.
	boss := HexUnit{
		UnitID: "ai_boss_1", OwnerID: "ai", Team: 2, Name: "年兽玄甲统领", Faction: "kunlun", Tier: 7,
		Element: ElemEarth, IsRanged: false, Q: 9, R: 3, HP: 420, MaxHP: 420, Attack: 48, Defense: 35, ResistPct: 0.15, CritRate: 0.10, Alive: true,
	}
	archer := HexUnit{
		UnitID: "ai_archer_1", OwnerID: "ai", Team: 2, Name: "赤羽道童射手", Faction: "danxia", Tier: 4,
		Element: ElemFire, IsRanged: true, Q: 10, R: 2, HP: 180, MaxHP: 180, Attack: 34, Defense: 15, ResistPct: 0.10, CritRate: 0.12, Alive: true,
	}
	r.snap.Units = append(r.snap.Units, boss, archer)
	r.aiAgents[boss.UnitID] = &ai.FastBrainAgent{
		UnitID: boss.UnitID, IsRanged: false, Personality: ai.PersonalityFeinter, FeintFreq: 0.65,
		Pos: ai.Vec2{X: float64(boss.Q), Y: float64(boss.R)},
	}
	r.aiAgents[archer.UnitID] = &ai.FastBrainAgent{
		UnitID: archer.UnitID, IsRanged: true, Personality: ai.PersonalityKiter, FeintFreq: 0.0,
		Pos: ai.Vec2{X: float64(archer.Q), Y: float64(archer.R)},
	}
	return r
}

// AddOrReconnectPlayer is idempotent so reconnecting players resume their exact hex unit state.
func (r *Room) AddOrReconnectPlayer(playerID, displayName, trialCosmetic string) (RoomSnapshot, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.players[playerID] {
		return r.cloneSnapshotLocked(), true
	}
	r.players[playerID] = true
	row := 2 + (len(r.players) % 4)
	unit := HexUnit{
		UnitID:       "hero_" + playerID,
		OwnerID:      playerID,
		Team:         1,
		Name:         displayName,
		Faction:      "qingyun",
		Tier:         6,
		Element:      ElemMetal,
		IsRanged:     false,
		Q:            1,
		R:            row,
		HP:           320,
		MaxHP:        320,
		Attack:       52,
		Defense:      28,
		ResistPct:    0.10,
		CritRate:     0.15,
		Alive:        true,
		CosmeticSkin: trialCosmetic,
	}
	r.snap.Units = append(r.snap.Units, unit)
	r.pushEventLocked(BattleEvent{Type: "player_joined", ActorID: playerID, Detail: displayName + " 入阵"})
	return r.cloneSnapshotLocked(), false
}

// ElementMultiplier enforces Wuxing 5-element counter cycle (+20% advantage, -10% disadvantage).
func ElementMultiplier(atk, def Element) float64 {
	counters := map[Element]Element{
		ElemMetal: ElemWood,
		ElemWood:  ElemEarth,
		ElemEarth: ElemWater,
		ElemWater: ElemFire,
		ElemFire:  ElemMetal,
	}
	if counters[atk] == def {
		return 1.20
	}
	if counters[def] == atk {
		return 0.90
	}
	return 1.0
}

// ComputeDamage matches docs/DESIGN_BLUEPRINT.md ratio defense + 75% resist cap + exposed +35% crit.
func ComputeDamage(attacker, defender HexUnit, isExposed bool, isCrit bool, randFactor float64) int {
	resist := defender.ResistPct
	if resist > 0.75 {
		resist = 0.75
	}
	if resist < 0 {
		resist = 0
	}
	defFactor := 100.0 / (100.0 + float64(maxInt(defender.Defense, 0)))
	elemMult := ElementMultiplier(attacker.Element, defender.Element)
	critMult := 1.0
	if isCrit {
		critMult = 1.5
	}
	if isExposed {
		critMult += ai.FeintPunishCritBonus // +35% punish crit bonus during 1.2s exposed window
	}
	raw := float64(attacker.Attack) * defFactor * (1.0 - resist) * elemMult * critMult * randFactor
	dmg := int(math.Round(raw))
	if dmg < 1 {
		dmg = 1
	}
	return dmg
}

func (r *Room) HandleAction(playerID string, act ClientAction, now time.Time) (RoomSnapshot, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.players[playerID] {
		return RoomSnapshot{}, false, errors.New("player not in room")
	}
	if r.snap.Phase == "settled" {
		return r.cloneSnapshotLocked(), false, errors.New("match already settled")
	}

	switch act.Type {
	case "move":
		if act.Q < 0 || act.Q >= GridWidth || act.R < 0 || act.R >= GridHeight {
			return RoomSnapshot{}, false, errors.New("hex coordinate out of bounds")
		}
		u := r.findUnitLocked(act.UnitID)
		if u == nil || u.OwnerID != playerID || !u.Alive {
			return RoomSnapshot{}, false, errors.New("invalid or unauthorized unit")
		}
		u.Q = act.Q
		u.R = act.R
		r.pushEventLocked(BattleEvent{Type: "move", ActorID: u.UnitID, Detail: fmt.Sprintf("(%d,%d)", u.Q, u.R)})

	case "attack", "feint_punish":
		atk := r.findUnitLocked(act.UnitID)
		def := r.findUnitLocked(act.TargetID)
		if atk == nil || def == nil || atk.OwnerID != playerID || !atk.Alive || !def.Alive {
			return RoomSnapshot{}, false, errors.New("invalid attack units")
		}
		exposed := act.Type == "feint_punish" || (def.ExposedUntilMs > now.UnixMilli())
		if ag, ok := r.aiAgents[def.UnitID]; ok && ag.IsExposed(now) {
			exposed = true
		}
		isCrit := exposed || r.rng.Float64() < atk.CritRate
		variance := 0.9 + r.rng.Float64()*0.2
		dmg := ComputeDamage(*atk, *def, exposed, isCrit, variance)

		// Cross-player elemental combo bonus (e.g., Fire after Wood/Wind or Water+Metal/Thunder).
		comboNote := ""
		if def.LastElementHit != "" && def.LastElementHit != atk.Element {
			dmg = int(math.Round(float64(dmg) * 1.18))
			comboNote = fmt.Sprintf(" [跨人连携 %s+%s]", def.LastElementHit, atk.Element)
		}
		def.LastElementHit = atk.Element
		def.HP -= dmg
		if def.HP <= 0 {
			def.HP = 0
			def.Alive = false
			// Team Relay Fever streak
			r.snap.FeverStreak++
			goldGain := 60
			if r.snap.FeverRoundsLeft > 0 {
				goldGain *= 2
			}
			r.snap.MatchGold += goldGain
			if r.snap.FeverStreak >= 5 {
				r.snap.FeverStreak = 0
				r.snap.FeverRoundsLeft = 2
				r.snap.FeverTriggers++
				r.pushEventLocked(BattleEvent{Type: "fever_triggered", ActorID: playerID, Detail: "全队接力连斩狂潮 Fever 触发！"})
			}
		}
		r.pushEventLocked(BattleEvent{Type: "damage", ActorID: atk.UnitID, Target: def.UnitID, Value: dmg, Detail: "命中" + comboNote})

	case "banish":
		if len(r.snap.BanishedSkills) >= 2 {
			return RoomSnapshot{}, false, errors.New("banish limit (2) reached")
		}
		r.snap.BanishedSkills = append(r.snap.BanishedSkills, act.SkillID)
		r.refreshChoicesLocked()
		r.pushEventLocked(BattleEvent{Type: "banish", ActorID: playerID, Detail: "封印技能 " + act.SkillID})

	case "reroll":
		if r.snap.RerollsLeft <= 0 {
			return RoomSnapshot{}, false, errors.New("no rerolls remaining this level")
		}
		r.snap.RerollsLeft--
		r.refreshChoicesLocked()
		r.pushEventLocked(BattleEvent{Type: "reroll", ActorID: playerID, Detail: "重随升级池"})

	case "skip_upgrade":
		r.snap.MatchGold += 80
		r.pushEventLocked(BattleEvent{Type: "skip_upgrade", ActorID: playerID, Value: 80, Detail: "跳过升级换取 80 局内金元宝"})

	case "buy_curio":
		var chosen *CurioItem
		for i := range r.snap.CurioShop {
			if r.snap.CurioShop[i].ItemID == act.ItemID {
				chosen = &r.snap.CurioShop[i]
				break
			}
		}
		if chosen == nil {
			return RoomSnapshot{}, false, errors.New("curio item not found")
		}
		if r.snap.MatchGold < chosen.Cost {
			return RoomSnapshot{}, false, errors.New("insufficient match gold")
		}
		r.snap.MatchGold -= chosen.Cost
		if u := r.findPlayerHeroLocked(playerID); u != nil {
			if chosen.ItemID == "curio_crit_scroll" {
				u.CritRate = math.Min(0.75, u.CritRate+0.15)
			} else if chosen.ItemID == "curio_heal_gourd" {
				u.HP = minInt(u.MaxHP, u.HP+int(float64(u.MaxHP)*0.35))
			}
		}
		r.pushEventLocked(BattleEvent{Type: "buy_curio", ActorID: playerID, Value: chosen.Cost, Detail: "奇货摊购得 " + chosen.Name})

	case "altar_sacrifice":
		u := r.findPlayerHeroLocked(playerID)
		if u == nil || !u.Alive {
			return RoomSnapshot{}, false, errors.New("hero not alive")
		}
		costHP := maxInt(1, int(float64(u.HP)*0.20))
		u.HP = maxInt(1, u.HP-costHP)
		u.CritRate = math.Min(0.85, u.CritRate+0.25)
		r.pushEventLocked(BattleEvent{Type: "altar_sacrifice", ActorID: playerID, Value: costHP, Detail: "新春祈福祭坛献祭 20% 血量换取高暴击祝福"})

	case "settle_debug":
		for i := range r.snap.Units {
			if r.snap.Units[i].Team == 2 {
				r.snap.Units[i].HP = 0
				r.snap.Units[i].Alive = false
			}
		}

	default:
		return RoomSnapshot{}, false, fmt.Errorf("unknown action type %q", act.Type)
	}

	// Step 20Hz Fast Brain response and advance round counters.
	r.stepFastBrainLocked(now)
	justSettled := r.checkWinConditionLocked()
	return r.cloneSnapshotLocked(), justSettled, nil
}

// RefreshMacroDirective runs Slow Brain asynchronously (never blocking 20Hz loop).
func (r *Room) RefreshMacroDirective(ctx context.Context) ai.MacroDirective {
	r.mu.Lock()
	live := r.buildLiveAIStateLocked(time.Now())
	enableLLM := r.enableLLM
	sb := r.slowBrain
	r.mu.Unlock()

	if sb == nil {
		return ai.LocalHeuristicDirective(live)
	}
	dir := sb.RequestDirective(ctx, enableLLM, live)

	// Re-validate asynchronously received directive against CURRENT live snapshot (stale/mutation guard).
	r.mu.Lock()
	defer r.mu.Unlock()
	freshLive := r.buildLiveAIStateLocked(time.Now())
	if validated, ok := ai.ValidateDirectiveAgainstLiveState(dir, freshLive); ok {
		r.snap.MacroDirective = validated
		return validated
	}
	fallback := ai.LocalHeuristicDirective(freshLive)
	r.snap.MacroDirective = fallback
	return fallback
}

func (r *Room) ExportQuickSave() ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return json.Marshal(r.snap)
}

func (r *Room) ImportQuickSave(raw []byte) error {
	var snap RoomSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.snap = snap
	return nil
}

func (r *Room) Snapshot() RoomSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cloneSnapshotLocked()
}

func (r *Room) PlayerIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.players))
	for id := range r.players {
		out = append(out, id)
	}
	return out
}

func (r *Room) DurationSec() int {
	d := int(time.Since(r.startedAt).Seconds())
	if d < 1 {
		return 1
	}
	return d
}

func (r *Room) stepFastBrainLocked(now time.Time) {
	targets := r.buildLiveAIStateLocked(now).Targets
	macro := r.snap.MacroDirective
	for i := range r.snap.Units {
		u := &r.snap.Units[i]
		if u.Team != 2 || !u.Alive {
			continue
		}
		ag, ok := r.aiAgents[u.UnitID]
		if !ok {
			continue
		}
		ag.Pos = ai.Vec2{X: float64(u.Q), Y: float64(u.R)}
		dec := ag.Tick20Hz(now, targets, r.snap.Hazards, &macro, r.rng)
		if dec.State == ai.StateFeintLunge {
			// Simulate baited feint opening 1.2s punish window on miss.
			ag.OnFeintMiss(now)
			u.ExposedUntilMs = ag.ExposedUntil.UnixMilli()
		}
	}
	r.snap.Round++
	if r.snap.FeverRoundsLeft > 0 {
		r.snap.FeverRoundsLeft--
	}
}

func (r *Room) buildLiveAIStateLocked(now time.Time) ai.LiveBattleState {
	targets := make([]ai.TargetSnapshot, 0)
	anyRescue := false
	for _, u := range r.snap.Units {
		if u.Team == 1 {
			if u.IsRescuing {
				anyRescue = true
			}
			targets = append(targets, ai.TargetSnapshot{
				UnitID:         u.UnitID,
				Pos:            ai.Vec2{X: float64(u.Q), Y: float64(u.R)},
				HPRatio:        float64(u.HP) / float64(maxInt(u.MaxHP, 1)),
				Alive:          u.Alive,
				IsRescuing:     u.IsRescuing,
				DashOnCooldown: u.DashOnCooldown,
				IsRanged:       u.IsRanged,
			})
		}
	}
	return ai.LiveBattleState{
		Now:             now,
		Targets:         targets,
		AnyActiveRescue: anyRescue,
		HealThreshold:   0.55,
	}
}

func (r *Room) checkWinConditionLocked() bool {
	if r.settledOnce {
		return false
	}
	enemyAlive := false
	for _, u := range r.snap.Units {
		if u.Team == 2 && u.Alive {
			enemyAlive = true
			break
		}
	}
	if !enemyAlive {
		r.snap.Phase = "settled"
		r.settledOnce = true
		r.pushEventLocked(BattleEvent{Type: "victory", ActorID: "team_1", Detail: "仙宗胜出，进入战后结算"})
		return true
	}
	return false
}

func (r *Room) refreshChoicesLocked() {
	banished := make(map[string]bool, len(r.snap.BanishedSkills))
	for _, id := range r.snap.BanishedSkills {
		banished[id] = true
	}
	avail := make([]LevelChoice, 0, len(defaultSkillPool))
	for _, c := range defaultSkillPool {
		if !banished[c.SkillID] {
			avail = append(avail, c)
		}
	}
	if len(avail) > 3 {
		avail = avail[:3]
	}
	r.snap.LevelChoices = avail
}

func (r *Room) findUnitLocked(unitID string) *HexUnit {
	for i := range r.snap.Units {
		if r.snap.Units[i].UnitID == unitID {
			return &r.snap.Units[i]
		}
	}
	return nil
}

func (r *Room) findPlayerHeroLocked(playerID string) *HexUnit {
	for i := range r.snap.Units {
		if r.snap.Units[i].OwnerID == playerID {
			return &r.snap.Units[i]
		}
	}
	return nil
}

func (r *Room) pushEventLocked(ev BattleEvent) {
	r.snap.RecentEvents = append(r.snap.RecentEvents, ev)
	if len(r.snap.RecentEvents) > 16 {
		r.snap.RecentEvents = r.snap.RecentEvents[len(r.snap.RecentEvents)-16:]
	}
}

func (r *Room) cloneSnapshotLocked() RoomSnapshot {
	cp := r.snap
	cp.Units = append([]HexUnit(nil), r.snap.Units...)
	cp.Hazards = append([]ai.HazardZone(nil), r.snap.Hazards...)
	cp.LevelChoices = append([]LevelChoice(nil), r.snap.LevelChoices...)
	cp.BanishedSkills = append([]string(nil), r.snap.BanishedSkills...)
	cp.CurioShop = append([]CurioItem(nil), r.snap.CurioShop...)
	cp.RecentEvents = append([]BattleEvent(nil), r.snap.RecentEvents...)
	cp.HostDLCIDs = append([]string(nil), r.snap.HostDLCIDs...)
	return cp
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
