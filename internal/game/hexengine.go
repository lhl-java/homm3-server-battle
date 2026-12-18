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
	"github.com/lhl-java/homm3-server-battle/internal/ticket"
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

type OverworldNode struct {
	NodeID     string `json:"node_id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"` // town | mine | curio | altar | camp | boss
	X          int    `json:"x"`    // 0..8
	Y          int    `json:"y"`    // 0..4
	OwnerTeam  int    `json:"owner_team"`
	Cleared    bool   `json:"cleared"`
	GoldIncome int    `json:"gold_income"`
}

type OverworldHero struct {
	PlayerID       string `json:"player_id"`
	DisplayName    string `json:"display_name"`
	Team           int    `json:"team"`
	Faction        string `json:"faction"`
	NodeID         string `json:"node_id"`
	X              int    `json:"x"`
	Y              int    `json:"y"`
	Mana           int    `json:"mana"`
	MaxMana        int    `json:"max_mana"`
	HeroLevel      int    `json:"hero_level"`
	HeroXP         int    `json:"hero_xp"`
	PendingLevelUp bool   `json:"pending_level_up"`
	CosmeticSkin   string `json:"cosmetic_skin,omitempty"`
}

type TownBuilding struct {
	BuildingID string `json:"building_id"`
	Name       string `json:"name"`
	Cost       int    `json:"cost"`
	Effect     string `json:"effect"`
	Built      bool   `json:"built"`
}

type HexUnit struct {
	UnitID         string  `json:"unit_id"`
	OwnerID        string  `json:"owner_id"`
	Team           int     `json:"team"` // 1 = allies / Team A, 2 = PVE AI / Team B
	Name           string  `json:"name"`
	Faction        string  `json:"faction"`
	Tier           int     `json:"tier"`
	Element        Element `json:"element"`
	SpriteKey      string  `json:"sprite_key"`
	IsRanged       bool    `json:"is_ranged"`
	MoveRange      int     `json:"move_range"`
	AttackRange    int     `json:"attack_range"`
	StackCount     int     `json:"stack_count"`
	HPPerUnit      int     `json:"hp_per_unit"`
	Q              int     `json:"q"`
	R              int     `json:"r"`
	HP             int     `json:"hp"`
	MaxHP          int     `json:"max_hp"`
	Attack         int     `json:"attack"`
	Defense        int     `json:"defense"`
	ResistPct      float64 `json:"resist_pct"` // Hard-capped at 0.75
	CritRate       float64 `json:"crit_rate"`
	Alive          bool    `json:"alive"`
	HasMoved       bool    `json:"has_moved"`
	HasActed       bool    `json:"has_acted"`
	Defending      bool    `json:"defending"`
	Waiting        bool    `json:"waiting"`
	Retaliated     bool    `json:"retaliated"`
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
	Desc    string `json:"desc"`
}

type CurioItem struct {
	ItemID string `json:"item_id"`
	Name   string `json:"name"`
	Cost   int    `json:"cost"`
	Effect string `json:"effect"`
}

type BattleEvent struct {
	Type    string `json:"type"`
	ActorID string `json:"actor_id"`
	Target  string `json:"target,omitempty"`
	Value   int    `json:"value,omitempty"`
	Crit    bool   `json:"crit,omitempty"`
	Detail  string `json:"detail"`
}

// RoomSnapshot uses strictly flat arrays compatible with Unity JsonUtility.
type RoomSnapshot struct {
	RoomID          string            `json:"room_id"`
	MatchID         string            `json:"match_id"`
	Mode            string            `json:"mode"` // pve_coop | pvp_duel | 2v2 | quick_duel
	TemplateCode    string            `json:"template_code,omitempty"`
	Round           int               `json:"round"`
	Phase           string            `json:"phase"` // overworld_sync | hex_combat | settled
	EncounterStage  int               `json:"encounter_stage"` // 1 = camp vanguard, 2 = boss / pvp clash
	WinnerTeam      int               `json:"winner_team"`
	PlayerCount     int               `json:"player_count"`
	ReadyPlayers    []string          `json:"ready_players"`
	TurnDeadlineMs  int64             `json:"turn_deadline_ms"`
	LastEmote       string            `json:"last_emote,omitempty"`
	FeverStreak     int               `json:"fever_streak"`
	FeverRoundsLeft int               `json:"fever_rounds_left"`
	FeverTriggers   int               `json:"fever_triggers"`
	MatchGold       int               `json:"match_gold"`
	GoldPerRound    int               `json:"gold_per_round"`
	HostDLCIDs      []string          `json:"host_dlc_ids"`
	TownBuildings   []TownBuilding    `json:"town_buildings"`
	Artifacts       []string          `json:"artifacts"`
	OverworldNodes  []OverworldNode   `json:"overworld_nodes"`
	OverworldHeroes []OverworldHero   `json:"overworld_heroes"`
	Units           []HexUnit         `json:"units"`
	Hazards         []ai.HazardZone   `json:"hazards"`
	LevelChoices    []LevelChoice     `json:"level_choices"`
	BanishedSkills  []string          `json:"banished_skills"`
	RerollsLeft     int               `json:"rerolls_left"`
	CurioShop       []CurioItem       `json:"curio_shop"`
	MacroDirective  ai.MacroDirective `json:"macro_directive"`
	RecentEvents    []BattleEvent     `json:"recent_events"`
}

type ClientAction struct {
	Type       string `json:"type"` // select_faction | overworld_move | build_town | recruit_stack | enter_hex_battle | move | attack | feint_punish | defend | wait | auto_turn | emote | cast_spell | end_turn | force_end_turn | pick_skill | banish | reroll | skip_upgrade | buy_curio | altar_sacrifice | settle_debug
	UnitID     string `json:"unit_id,omitempty"`
	TargetID   string `json:"target_id,omitempty"`
	Faction    string `json:"faction,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
	BuildingID string `json:"building_id,omitempty"`
	EmoteID    string `json:"emote_id,omitempty"`
	Q          int    `json:"q,omitempty"`
	R          int    `json:"r,omitempty"`
	SkillID    string `json:"skill_id,omitempty"`
	ItemID     string `json:"item_id,omitempty"`
	ComboElem  string `json:"combo_elem,omitempty"`
}

type Room struct {
	mu            sync.Mutex
	snap          RoomSnapshot
	players       map[string]int // playerID -> team (1 or 2)
	aiAgents      map[string]*ai.FastBrainAgent
	slowBrain     *ai.SlowBrain
	enableLLM     bool
	enableEaster  bool
	allowDebug    bool
	template      *ticket.PVETemplateParams
	rewardCapMult float64
	rng           *rand.Rand
	startedAt     time.Time
	settledOnce   bool
}

var defaultSkillPool = []LevelChoice{
	{SkillID: "sk_sword_array", Name: "太乙剑阵", Branch: "metal", Desc: "全军攻击 +15%"},
	{SkillID: "sk_phoenix_fire", Name: "离火丹炉", Branch: "fire", Desc: "暴击率 +10%"},
	{SkillID: "sk_jade_shield", Name: "沧溟玉盾", Branch: "water", Desc: "全军生命上限 +18% 并回血"},
	{SkillID: "sk_fortune_coin", Name: "聚宝金钱雨", Branch: "earth", Desc: "立即获得 180 金元宝"},
	{SkillID: "sk_wind_step", Name: "御风缩地", Branch: "wood", Desc: "全军六边形机动 +1 格"},
	{SkillID: "sk_thunder_link", Name: "九霄引雷", Branch: "metal", Desc: "法力上限 +30 并回满法力"},
}

func defaultTownBuildings() []TownBuilding {
	return []TownBuilding{
		{BuildingID: "fortune_hall", Name: "聚宝阁", Cost: 160, Effect: "每回合产金 +140"},
		{BuildingID: "spell_tower", Name: "炼丹仙塔", Cost: 180, Effect: "法力上限+30，仙法威力+25%"},
		{BuildingID: "barracks_lv2", Name: "仙兵演武场", Cost: 200, Effect: "全军攻+18%/血+15%，募兵翻倍"},
		{BuildingID: "bastion_wall", Name: "八卦护城阵", Cost: 150, Effect: "全军防御+20%，抗性+10%"},
	}
}

func defaultOverworldNodes() []OverworldNode {
	return []OverworldNode{
		{NodeID: "node_town", Name: "仙山主城", Kind: "town", X: 1, Y: 2, OwnerTeam: 1, GoldIncome: 100},
		{NodeID: "node_mine_n", Name: "北坡聚宝矿", Kind: "mine", X: 3, Y: 1, OwnerTeam: 0, GoldIncome: 120},
		{NodeID: "node_mine_s", Name: "南溪金元矿", Kind: "mine", X: 3, Y: 3, OwnerTeam: 0, GoldIncome: 120},
		{NodeID: "node_curio", Name: "新春奇货摊", Kind: "curio", X: 5, Y: 1, OwnerTeam: 0},
		{NodeID: "node_altar", Name: "祈福高风险祭坛", Kind: "altar", X: 5, Y: 3, OwnerTeam: 0},
		{NodeID: "node_camp", Name: "秘境妖卫营", Kind: "camp", X: 6, Y: 2, OwnerTeam: 2},
		{NodeID: "node_boss", Name: "年兽玄甲大殿", Kind: "boss", X: 8, Y: 2, OwnerTeam: 2},
	}
}

func NewRoom(roomID, mode, templateCode string, hostDLCIDs []string, slowBrain *ai.SlowBrain) *Room {
	return NewRoomWithOptions(roomID, mode, templateCode, nil, hostDLCIDs, slowBrain, true)
}

func NewRoomWithOptions(roomID, mode, templateCode string, tpl *ticket.PVETemplateParams, hostDLCIDs []string, slowBrain *ai.SlowBrain, allowDebug bool) *Room {
	now := time.Now()
	if mode == "" {
		mode = "pve_coop"
	}
	enableLLM := true
	enableEaster := false
	rewardCap := 1.0
	var tplCopy *ticket.PVETemplateParams
	if tpl != nil {
		cp := *tpl
		tplCopy = &cp
		enableLLM = cp.EnableLLM
		enableEaster = cp.EnableEaster
		if cp.RewardCapMult > 0 && cp.RewardCapMult <= 1.0 {
			rewardCap = cp.RewardCapMult
		}
	}
	r := &Room{
		players:       make(map[string]int),
		aiAgents:      make(map[string]*ai.FastBrainAgent),
		slowBrain:     slowBrain,
		enableLLM:     enableLLM,
		enableEaster:  enableEaster,
		allowDebug:    allowDebug,
		template:      tplCopy,
		rewardCapMult: rewardCap,
		rng:           rand.New(rand.NewSource(now.UnixNano())),
		startedAt:     now,
		snap: RoomSnapshot{
			RoomID:          roomID,
			MatchID:         fmt.Sprintf("match_%s_%d", roomID, now.Unix()),
			Mode:            mode,
			TemplateCode:    templateCode,
			Round:           1,
			Phase:           "hex_combat",
			EncounterStage:  2,
			ReadyPlayers:    []string{},
			TurnDeadlineMs:  now.Add(35 * time.Second).UnixMilli(),
			MatchGold:       320,
			GoldPerRound:    100,
			HostDLCIDs:      append([]string(nil), hostDLCIDs...),
			TownBuildings:   defaultTownBuildings(),
			Artifacts:       []string{},
			OverworldNodes:  defaultOverworldNodes(),
			OverworldHeroes: []OverworldHero{},
			Units:           []HexUnit{},
			Hazards: []ai.HazardZone{
				{ID: "hz_fire_1", Center: ai.Vec2{X: 5, Y: 3}, Radius: 1.5},
			},
			LevelChoices:   append([]LevelChoice(nil), defaultSkillPool[:3]...),
			BanishedSkills: []string{},
			RerollsLeft:    1,
			CurioShop: []CurioItem{
				{ItemID: "curio_crit_scroll", Name: "招财暴击符（当局+15%暴击）", Cost: 120, Effect: "+15% crit"},
				{ItemID: "curio_heal_gourd", Name: "回春玉葫芦（全军回复35%血）", Cost: 100, Effect: "heal 35% HP"},
				{ItemID: "curio_mana_tea", Name: "清心仙茶（回复50法力）", Cost: 80, Effect: "+50 mana"},
			},
			RecentEvents: []BattleEvent{},
		},
	}

	if mode != "pvp_duel" && mode != "2v2" {
		r.spawnDefaultPVEEnemiesLocked()
	}
	return r
}

func (r *Room) spawnDefaultPVEEnemiesLocked() {
	enemies := []struct {
		unit HexUnit
		pers ai.Personality
		fnt  float64
	}{
		{
			unit: HexUnit{
				UnitID: "ai_boss_1", OwnerID: "ai", Team: 2, Name: "年兽玄甲统领", Faction: "kunlun", Tier: 7,
				Element: ElemEarth, SpriteKey: "boss_nianshou_general", IsRanged: false, MoveRange: 4, AttackRange: 1,
				StackCount: 2, HPPerUnit: 210, Q: 9, R: 3, HP: 420, MaxHP: 420, Attack: 48, Defense: 35, ResistPct: 0.15, CritRate: 0.12, Alive: true,
			},
			pers: ai.PersonalityFeinter, fnt: 0.65,
		},
		{
			unit: HexUnit{
				UnitID: "ai_archer_1", OwnerID: "ai", Team: 2, Name: "赤羽道童射手", Faction: "danxia", Tier: 4,
				Element: ElemFire, SpriteKey: "unit_danxia_phoenix", IsRanged: true, MoveRange: 3, AttackRange: 7,
				StackCount: 6, HPPerUnit: 32, Q: 10, R: 1, HP: 192, MaxHP: 192, Attack: 34, Defense: 15, ResistPct: 0.10, CritRate: 0.12, Alive: true,
			},
			pers: ai.PersonalityKiter, fnt: 0.0,
		},
		{
			unit: HexUnit{
				UnitID: "ai_flanker_1", OwnerID: "ai", Team: 2, Name: "金蟾先锋队", Faction: "kunlun", Tier: 3,
				Element: ElemWood, SpriteKey: "pet_golden_toad_spring", IsRanged: false, MoveRange: 4, AttackRange: 1,
				StackCount: 8, HPPerUnit: 26, Q: 8, R: 5, HP: 208, MaxHP: 208, Attack: 30, Defense: 18, ResistPct: 0.08, CritRate: 0.10, Alive: true,
			},
			pers: ai.PersonalityFlanker, fnt: 0.35,
		},
	}
	for _, e := range enemies {
		u, pers, fnt := r.applyTemplateToEnemyLocked(e.unit, e.pers, e.fnt)
		r.snap.Units = append(r.snap.Units, u)
		r.aiAgents[u.UnitID] = &ai.FastBrainAgent{
			UnitID: u.UnitID, IsRanged: u.IsRanged, Personality: pers, FeintFreq: fnt,
			Pos: ai.Vec2{X: float64(u.Q), Y: float64(u.R)},
		}
	}
}

func (r *Room) applyTemplateToEnemyLocked(u HexUnit, pers ai.Personality, fnt float64) (HexUnit, ai.Personality, float64) {
	if r.template == nil {
		return u, pers, fnt
	}
	t := r.template
	if t.HPMult >= 0.6 && t.HPMult <= 2.5 {
		u.HPPerUnit = maxInt(10, int(math.Round(float64(u.HPPerUnit)*t.HPMult)))
	}
	if t.SpawnRateMult >= 0.5 && t.SpawnRateMult <= 2.0 {
		u.StackCount = maxInt(1, int(math.Round(float64(u.StackCount)*t.SpawnRateMult)))
	}
	u.MaxHP = u.StackCount * u.HPPerUnit
	u.HP = u.MaxHP
	if t.SpeedMult >= 0.7 && t.SpeedMult <= 1.5 {
		u.MoveRange = clampInt(int(math.Round(float64(u.MoveRange)*t.SpeedMult)), 2, 7)
	}
	if t.Personality != "" && t.Personality != "balanced" {
		pers = ai.Personality(t.Personality)
	}
	if t.FeintFreq >= 0 && t.FeintFreq <= 1.0 && !u.IsRanged {
		fnt = t.FeintFreq
	}
	return u, pers, fnt
}

// AddOrReconnectPlayer is idempotent so reconnecting players resume their exact multi-stack state.
func (r *Room) AddOrReconnectPlayer(playerID, displayName, trialCosmetic string) (RoomSnapshot, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.players[playerID]; exists {
		return r.cloneSnapshotLocked(), true
	}

	team := 1
	if (r.snap.Mode == "pvp_duel" || r.snap.Mode == "2v2") && len(r.players)%2 == 1 {
		team = 2
	}
	r.players[playerID] = team
	r.snap.PlayerCount = len(r.players)

	startNode := "node_town"
	ox, oy := 1, 2
	if team == 2 {
		startNode = "node_boss"
		ox, oy = 8, 2
	}
	r.snap.OverworldHeroes = append(r.snap.OverworldHeroes, OverworldHero{
		PlayerID:     playerID,
		DisplayName:  displayName,
		Team:         team,
		Faction:      "qingyun",
		NodeID:       startNode,
		X:            ox,
		Y:            oy,
		Mana:         60,
		MaxMana:      80,
		HeroLevel:    1,
		HeroXP:       0,
		CosmeticSkin: trialCosmetic,
	})
	r.spawnFactionArmyForPlayerLocked(playerID, displayName, team, "qingyun", trialCosmetic)
	r.pushEventLocked(BattleEvent{Type: "player_joined", ActorID: playerID, Detail: fmt.Sprintf("%s（阵营%d）率三路道兵入阵", displayName, team)})
	return r.cloneSnapshotLocked(), false
}

func (r *Room) spawnFactionArmyForPlayerLocked(playerID, displayName string, team int, faction, cosmetic string) {
	// Remove previous units owned by this player (if switching faction before combat moves)
	kept := make([]HexUnit, 0, len(r.snap.Units))
	for _, u := range r.snap.Units {
		if u.OwnerID != playerID {
			kept = append(kept, u)
		}
	}
	r.snap.Units = kept

	baseQ := 1
	backQ := 0
	if team == 2 {
		baseQ = 9
		backQ = 10
	}
	slotShift := (len(r.players) - 1) % 2
	rowMid := 3 - slotShift

	type stackSpec struct {
		suffix    string
		name      string
		tier      int
		elem      Element
		sprite    string
		ranged    bool
		move      int
		atkRange  int
		count     int
		hpPer     int
		atk       int
		def       int
		crit      float64
		q, row    int
	}

	var specs []stackSpec
	switch faction {
	case "danxia":
		specs = []stackSpec{
			{"", displayName + "·朱雀离火凤", 7, ElemFire, "unit_danxia_phoenix", true, 4, 7, 2, 175, 58, 28, 0.20, baseQ, rowMid},
			{"_ranged", "火羽道童弩手", 3, ElemFire, "unit_penglai_archer", true, 3, 7, 8, 28, 36, 16, 0.14, backQ, clampInt(rowMid-2, 0, GridHeight-1)},
			{"_front", "丹炉护法力士", 4, ElemWood, "pet_golden_toad_spring", false, 4, 1, 6, 48, 38, 28, 0.10, baseQ + dirTeam(team), clampInt(rowMid+1, 0, GridHeight-1)},
		}
	case "penglai":
		specs = []stackSpec{
			{"", displayName + "·沧溟仙君", 7, ElemWater, "hero_spring_caishen", false, 4, 1, 2, 190, 54, 34, 0.16, baseQ, rowMid},
			{"_ranged", "蓬莱仙鹤弓手", 4, ElemWater, "unit_penglai_archer", true, 3, 7, 8, 30, 40, 18, 0.16, backQ, clampInt(rowMid-2, 0, GridHeight-1)},
			{"_front", "寒玉玄冰卫", 3, ElemMetal, "pet_golden_toad_spring", false, 4, 1, 7, 44, 34, 30, 0.10, baseQ + dirTeam(team), clampInt(rowMid+1, 0, GridHeight-1)},
		}
	case "kunlun":
		specs = []stackSpec{
			{"", displayName + "·麒麟招财尊", 7, ElemEarth, "unit_kunlun_qilin", false, 4, 1, 2, 205, 56, 36, 0.20, baseQ, rowMid},
			{"_ranged", "招财爆竹投石手", 3, ElemFire, "unit_danxia_phoenix", true, 3, 7, 7, 30, 38, 18, 0.15, backQ, clampInt(rowMid-2, 0, GridHeight-1)},
			{"_front", "三足金蟾重卫", 4, ElemEarth, "pet_golden_toad_spring", false, 3, 1, 6, 52, 36, 32, 0.12, baseQ + dirTeam(team), clampInt(rowMid+1, 0, GridHeight-1)},
		}
	default: // qingyun
		specs = []stackSpec{
			{"", displayName + "·太乙剑仙", 6, ElemMetal, "hero_spring_caishen", false, 5, 1, 2, 165, 56, 28, 0.18, baseQ, rowMid},
			{"_ranged", "竹林飞剑道童", 3, ElemWood, "unit_penglai_archer", true, 3, 7, 8, 28, 38, 16, 0.14, backQ, clampInt(rowMid-2, 0, GridHeight-1)},
			{"_front", "招财金蟾福卫", 4, ElemMetal, "pet_golden_toad_spring", false, 4, 1, 6, 46, 36, 28, 0.12, baseQ + dirTeam(team), clampInt(rowMid+1, 0, GridHeight-1)},
		}
	}

	for _, sp := range specs {
		maxHP := sp.count * sp.hpPer
		r.snap.Units = append(r.snap.Units, HexUnit{
			UnitID:       "hero_" + playerID + sp.suffix,
			OwnerID:      playerID,
			Team:         team,
			Name:         sp.name,
			Faction:      faction,
			Tier:         sp.tier,
			Element:      sp.elem,
			SpriteKey:    sp.sprite,
			IsRanged:     sp.ranged,
			MoveRange:    sp.move,
			AttackRange:  sp.atkRange,
			StackCount:   sp.count,
			HPPerUnit:    sp.hpPer,
			Q:            clampInt(sp.q, 0, GridWidth-1),
			R:            clampInt(sp.row, 0, GridHeight-1),
			HP:           maxHP,
			MaxHP:        maxHP,
			Attack:       sp.atk,
			Defense:      sp.def,
			ResistPct:    0.10,
			CritRate:     sp.crit,
			Alive:        true,
			CosmeticSkin: cosmetic,
		})
	}
}

func dirTeam(team int) int {
	if team == 2 {
		return -1
	}
	return 1
}

// HexDistance computes exact odd-r offset hex grid distance.
func HexDistance(q1, r1, q2, r2 int) int {
	x1 := q1 - (r1-(r1&1))/2
	z1 := r1
	y1 := -x1 - z1
	x2 := q2 - (r2-(r2&1))/2
	z2 := r2
	y2 := -x2 - z2
	return (absInt(x1-x2) + absInt(y1-y2) + absInt(z1-z2)) / 2
}

// ElementMultiplier enforces Wuxing 5-element counter cycle (+15% advantage, -8% disadvantage; Monte Carlo balanced).
func ElementMultiplier(atk, def Element) float64 {
	counters := map[Element]Element{
		ElemMetal: ElemWood,
		ElemWood:  ElemEarth,
		ElemEarth: ElemWater,
		ElemWater: ElemFire,
		ElemFire:  ElemMetal,
	}
	if counters[atk] == def {
		return 1.15
	}
	if counters[def] == atk {
		return 0.92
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
	effDef := float64(maxInt(defender.Defense, 0))
	if defender.Defending {
		effDef *= 1.35
	}
	defFactor := 100.0 / (100.0 + effDef)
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
	playerTeam, inRoom := r.players[playerID]
	if !inRoom {
		return RoomSnapshot{}, false, errors.New("player not in room")
	}
	if r.snap.Phase == "settled" {
		return r.cloneSnapshotLocked(), false, errors.New("match already settled")
	}

	switch act.Type {
	case "select_faction":
		fac := act.Faction
		if fac != "qingyun" && fac != "danxia" && fac != "penglai" && fac != "kunlun" {
			return RoomSnapshot{}, false, fmt.Errorf("invalid faction %q", fac)
		}
		hero := r.findOverworldHeroLocked(playerID)
		disp := playerID
		cosm := ""
		if hero != nil {
			hero.Faction = fac
			disp = hero.DisplayName
			cosm = hero.CosmeticSkin
		}
		r.spawnFactionArmyForPlayerLocked(playerID, disp, playerTeam, fac, cosm)
		r.pushEventLocked(BattleEvent{Type: "faction_selected", ActorID: playerID, Detail: "切换仙宗阵营: " + fac})
		return r.cloneSnapshotLocked(), false, nil

	case "overworld_move":
		nodeID := act.NodeID
		if nodeID == "" {
			nodeID = act.TargetID
		}
		node := r.findNodeLocked(nodeID)
		if node == nil {
			return RoomSnapshot{}, false, fmt.Errorf("overworld node %q not found", nodeID)
		}
		hero := r.findOverworldHeroLocked(playerID)
		if hero != nil {
			hero.NodeID = node.NodeID
			hero.X = node.X
			hero.Y = node.Y
		}
		switch node.Kind {
		case "mine":
			if node.OwnerTeam != playerTeam {
				node.OwnerTeam = playerTeam
				r.snap.MatchGold += 120
				r.recalcGoldIncomeLocked()
				r.pushEventLocked(BattleEvent{Type: "mine_captured", ActorID: playerID, Value: 120, Detail: "占领" + node.Name + "，立即获120元宝并提升每回合产金"})
			}
		case "camp":
			if !node.Cleared && r.snap.Mode != "pvp_duel" && r.snap.Mode != "2v2" {
				r.snap.EncounterStage = 1
				r.spawnCampVanguardLocked()
				r.snap.Phase = "hex_combat"
				r.pushEventLocked(BattleEvent{Type: "enter_combat", ActorID: playerID, Detail: "踏入" + node.Name + "（秘境先锋战），清剿后掉落【招财玉如意】神兵！"})
			} else {
				r.pushEventLocked(BattleEvent{Type: "overworld_move", ActorID: playerID, Detail: node.Name + " 已清剿，可直取年兽玄甲大殿！"})
			}
		case "boss":
			if r.snap.EncounterStage == 1 && r.snap.Mode != "pvp_duel" && r.snap.Mode != "2v2" {
				r.snap.EncounterStage = 2
				r.clearAIUnitsLocked()
				r.spawnDefaultPVEEnemiesLocked()
			}
			r.snap.Phase = "hex_combat"
			r.pushEventLocked(BattleEvent{Type: "enter_combat", ActorID: playerID, Detail: "踏入" + node.Name + "，开启年兽玄甲终极决战！"})
		default:
			r.pushEventLocked(BattleEvent{Type: "overworld_move", ActorID: playerID, Detail: "抵达" + node.Name})
		}
		return r.cloneSnapshotLocked(), false, nil

	case "build_town":
		var b *TownBuilding
		for i := range r.snap.TownBuildings {
			if r.snap.TownBuildings[i].BuildingID == act.BuildingID {
				b = &r.snap.TownBuildings[i]
				break
			}
		}
		if b == nil {
			return RoomSnapshot{}, false, fmt.Errorf("town building %q not found", act.BuildingID)
		}
		if b.Built {
			return RoomSnapshot{}, false, errors.New("building already constructed")
		}
		if r.snap.MatchGold < b.Cost {
			return RoomSnapshot{}, false, fmt.Errorf("insufficient match gold (need %d)", b.Cost)
		}
		r.snap.MatchGold -= b.Cost
		b.Built = true
		switch b.BuildingID {
		case "fortune_hall":
			r.recalcGoldIncomeLocked()
		case "spell_tower":
			for i := range r.snap.OverworldHeroes {
				if r.snap.OverworldHeroes[i].Team == playerTeam {
					r.snap.OverworldHeroes[i].MaxMana += 30
					r.snap.OverworldHeroes[i].Mana = minInt(r.snap.OverworldHeroes[i].MaxMana, r.snap.OverworldHeroes[i].Mana+30)
				}
			}
		case "barracks_lv2":
			for i := range r.snap.Units {
				if r.snap.Units[i].Team == playerTeam && r.snap.Units[i].Alive {
					u := &r.snap.Units[i]
					u.Attack = int(math.Round(float64(u.Attack) * 1.18))
					u.MaxHP = int(math.Round(float64(u.MaxHP) * 1.15))
					u.HP = minInt(u.MaxHP, u.HP+int(float64(u.MaxHP)*0.15))
					syncStackCount(u)
				}
			}
		case "bastion_wall":
			for i := range r.snap.Units {
				if r.snap.Units[i].Team == playerTeam && r.snap.Units[i].Alive {
					u := &r.snap.Units[i]
					u.Defense = int(math.Round(float64(u.Defense) * 1.20))
					u.ResistPct = math.Min(0.75, u.ResistPct+0.10)
				}
			}
		}
		r.pushEventLocked(BattleEvent{Type: "build_town", ActorID: playerID, Value: b.Cost, Detail: fmt.Sprintf("仙山主城建成【%s】：%s", b.Name, b.Effect)})
		return r.cloneSnapshotLocked(), false, nil

	case "enter_hex_battle":
		r.snap.Phase = "hex_combat"
		r.pushEventLocked(BattleEvent{Type: "enter_combat", ActorID: playerID, Detail: "全军列阵，开启六边形战棋！"})
		return r.cloneSnapshotLocked(), false, nil

	case "recruit_stack":
		const cost = 100
		if r.snap.MatchGold < cost {
			return RoomSnapshot{}, false, errors.New("insufficient match gold to recruit (need 100)")
		}
		u := r.findUnitLocked(act.UnitID)
		if u == nil {
			u = r.findPlayerHeroLocked(playerID)
		}
		if u == nil || u.OwnerID != playerID {
			return RoomSnapshot{}, false, errors.New("invalid unit for recruit")
		}
		r.snap.MatchGold -= cost
		addCount := 2
		if u.Tier <= 4 {
			addCount = 3
		}
		if r.isBuildingBuiltLocked("barracks_lv2") {
			addCount *= 2
		}
		u.StackCount += addCount
		addHP := addCount * maxInt(u.HPPerUnit, 40)
		u.MaxHP += addHP
		u.HP = minInt(u.MaxHP, u.HP+addHP)
		u.Alive = true
		r.pushEventLocked(BattleEvent{Type: "recruit", ActorID: u.UnitID, Value: addCount, Detail: fmt.Sprintf("主城募兵 +%d 编队", addCount)})
		return r.cloneSnapshotLocked(), false, nil

	case "move":
		if act.Q < 0 || act.Q >= GridWidth || act.R < 0 || act.R >= GridHeight {
			return RoomSnapshot{}, false, errors.New("hex coordinate out of bounds")
		}
		u := r.findUnitLocked(act.UnitID)
		if u == nil || u.OwnerID != playerID || !u.Alive {
			return RoomSnapshot{}, false, errors.New("invalid or unauthorized unit")
		}
		if u.HasMoved || u.HasActed {
			return RoomSnapshot{}, false, errors.New("unit already moved or acted this round")
		}
		if r.isHexOccupiedLocked(act.Q, act.R, u.UnitID) {
			return RoomSnapshot{}, false, errors.New("target hex occupied")
		}
		distHex := HexDistance(u.Q, u.R, act.Q, act.R)
		if distHex == 0 {
			return RoomSnapshot{}, false, errors.New("unit is already on target hex")
		}
		if u.MoveRange > 0 && distHex > u.MoveRange {
			return RoomSnapshot{}, false, fmt.Errorf("move distance %d exceeds range %d", distHex, u.MoveRange)
		}
		u.Q = act.Q
		u.R = act.R
		u.HasMoved = true
		r.pushEventLocked(BattleEvent{Type: "move", ActorID: u.UnitID, Detail: fmt.Sprintf("%s 移动至 (%d,%d)", u.Name, u.Q, u.R)})

	case "attack", "feint_punish":
		atk := r.findUnitLocked(act.UnitID)
		def := r.findUnitLocked(act.TargetID)
		if atk == nil || def == nil || atk.OwnerID != playerID || !atk.Alive || !def.Alive {
			return RoomSnapshot{}, false, errors.New("invalid attack units")
		}
		if atk.HasActed {
			return RoomSnapshot{}, false, errors.New("unit already acted this round")
		}
		if atk.Team == def.Team {
			return RoomSnapshot{}, false, errors.New("cannot attack allied unit")
		}
		atkDist := HexDistance(atk.Q, atk.R, def.Q, def.R)
		if atkDist > maxInt(atk.AttackRange, 1) {
			return RoomSnapshot{}, false, fmt.Errorf("target out of attack range (%d > %d)", atkDist, maxInt(atk.AttackRange, 1))
		}
		exposed := act.Type == "feint_punish" || (def.ExposedUntilMs > now.UnixMilli())
		if ag, ok := r.aiAgents[def.UnitID]; ok && ag.IsExposed(now) {
			exposed = true
		}
		critChance := atk.CritRate
		if atk.Waiting {
			critChance = math.Min(0.95, critChance+0.10)
		}
		isCrit := exposed || r.rng.Float64() < critChance
		variance := 0.9 + r.rng.Float64()*0.2
		dmg := ComputeDamage(*atk, *def, exposed, isCrit, variance)

		// Ranged melee-engagement penalty if enemy is adjacent
		if atk.IsRanged && HexDistance(atk.Q, atk.R, def.Q, def.R) <= 1 {
			dmg = maxInt(1, int(math.Round(float64(dmg)*0.65)))
		}

		// Cross-player elemental combo bonus
		comboNote := ""
		if def.LastElementHit != "" && def.LastElementHit != atk.Element {
			dmg = int(math.Round(float64(dmg) * 1.18))
			comboNote = fmt.Sprintf(" [五行连携 %s+%s]", def.LastElementHit, atk.Element)
		}
		def.LastElementHit = atk.Element
		atk.HasActed = true
		r.applyDamageLocked(atk, def, dmg, isCrit, exposed, comboNote, playerID)

		// Automatic 1-per-round melee retaliation
		if def.Alive && !atk.IsRanged && !def.Retaliated && HexDistance(atk.Q, atk.R, def.Q, def.R) <= 1 {
			def.Retaliated = true
			retDmg := maxInt(1, int(math.Round(float64(ComputeDamage(*def, *atk, false, false, 1.0))*0.65)))
			r.applyDamageLocked(def, atk, retDmg, false, false, " [反击]", def.OwnerID)
		}

	case "defend":
		u := r.findUnitLocked(act.UnitID)
		if u == nil {
			u = r.findPlayerHeroLocked(playerID)
		}
		if u == nil || u.OwnerID != playerID || !u.Alive {
			return RoomSnapshot{}, false, errors.New("invalid unit to defend")
		}
		if u.HasActed {
			return RoomSnapshot{}, false, errors.New("unit already acted this round")
		}
		u.Defending = true
		u.HasActed = true
		r.pushEventLocked(BattleEvent{Type: "defend", ActorID: u.UnitID, Detail: u.Name + " 结阵防御（本回合防御 +35%）"})

	case "wait":
		u := r.findUnitLocked(act.UnitID)
		if u == nil {
			u = r.findPlayerHeroLocked(playerID)
		}
		if u == nil || u.OwnerID != playerID || !u.Alive {
			return RoomSnapshot{}, false, errors.New("invalid unit to wait")
		}
		u.Waiting = true
		r.pushEventLocked(BattleEvent{Type: "wait", ActorID: u.UnitID, Detail: u.Name + " 蓄势待发（本回合暴击率 +10%）"})

	case "auto_turn":
		acted := 0
		for i := range r.snap.Units {
			u := &r.snap.Units[i]
			if u.OwnerID != playerID || !u.Alive || u.HasActed {
				continue
			}
			target := r.pickBestAutoTargetLocked(u, now)
			if target == nil {
				break
			}
			dist := HexDistance(u.Q, u.R, target.Q, target.R)
			if dist > maxInt(u.AttackRange, 1) {
				nq, nr := r.stepTowardHexLocked(u.Q, u.R, target.Q, target.R, maxInt(u.MoveRange, 1), u.UnitID)
				u.Q, u.R = nq, nr
				dist = HexDistance(u.Q, u.R, target.Q, target.R)
			}
			if dist <= maxInt(u.AttackRange, 1) {
				exposed := target.ExposedUntilMs > now.UnixMilli()
				if ag, ok := r.aiAgents[target.UnitID]; ok && ag.IsExposed(now) {
					exposed = true
				}
				isCrit := exposed || r.rng.Float64() < u.CritRate
				dmg := ComputeDamage(*u, *target, exposed, isCrit, 0.92+r.rng.Float64()*0.16)
				comboNote := ""
				if target.LastElementHit != "" && target.LastElementHit != u.Element {
					dmg = int(math.Round(float64(dmg) * 1.18))
					comboNote = fmt.Sprintf(" [托管连携 %s+%s]", target.LastElementHit, u.Element)
				}
				target.LastElementHit = u.Element
				u.HasActed = true
				r.applyDamageLocked(u, target, dmg, isCrit, exposed, comboNote, playerID)
			} else {
				u.Defending = true
				u.HasActed = true
			}
			acted++
		}
		r.pushEventLocked(BattleEvent{Type: "auto_turn", ActorID: playerID, Value: acted, Detail: fmt.Sprintf("手游一键托管：自动指挥 %d 路道兵行动完毕", acted)})

	case "emote":
		emoteMap := map[string]string{
			"focus_boss":  "🎯 集火年兽！破绽已开！",
			"combo_ready": "⚡ 留怪接五行连携！",
			"gg_spring":   "🧧 新春大吉，财源滚滚！",
			"nice_crit":   "🔥 漂亮暴击！全队起势！",
			"wait_me":     "🛡️ 等我一步，先加护盾！",
		}
		text := emoteMap[act.EmoteID]
		if text == "" {
			text = "🧧 仙友发出战术信号！"
		}
		disp := playerID
		if hero := r.findOverworldHeroLocked(playerID); hero != nil {
			disp = hero.DisplayName
		}
		r.snap.LastEmote = disp + ": " + text
		r.pushEventLocked(BattleEvent{Type: "emote", ActorID: playerID, Detail: r.snap.LastEmote})
		return r.cloneSnapshotLocked(), false, nil

	case "cast_spell":
		hero := r.findOverworldHeroLocked(playerID)
		if hero == nil {
			return RoomSnapshot{}, false, errors.New("hero not found")
		}
		spellMult := 1.0
		if r.isBuildingBuiltLocked("spell_tower") {
			spellMult = 1.25
		}
		switch act.SkillID {
		case "spell_fire_rain":
			if hero.Mana < 25 {
				return RoomSnapshot{}, false, errors.New("mana insufficient (need 25)")
			}
			hero.Mana -= 25
			tq, tr := clampInt(act.Q, 0, GridWidth-1), clampInt(act.R, 0, GridHeight-1)
			r.snap.Hazards = append(r.snap.Hazards, ai.HazardZone{
				ID:     fmt.Sprintf("hz_cast_%d", now.UnixNano()%10000),
				Center: ai.Vec2{X: float64(tq), Y: float64(tr)},
				Radius: 1.6,
			})
			if len(r.snap.Hazards) > 4 {
				r.snap.Hazards = r.snap.Hazards[len(r.snap.Hazards)-4:]
			}
			hits := 0
			for i := range r.snap.Units {
				u := &r.snap.Units[i]
				if u.Team != playerTeam && u.Alive && HexDistance(u.Q, u.R, tq, tr) <= 2 {
					dmg := int(math.Round(float64(55+hero.HeroLevel*10) * spellMult))
					u.LastElementHit = ElemFire
					r.applyDamageLocked(nil, u, dmg, false, false, " [离火焚阵]", playerID)
					hits++
				}
			}
			r.pushEventLocked(BattleEvent{Type: "spell", ActorID: playerID, Value: hits, Detail: fmt.Sprintf("施放【离火焚阵】(%d,%d)，生成持续火阵命中 %d 目标", tq, tr, hits)})

		case "spell_jade_heal":
			if hero.Mana < 20 {
				return RoomSnapshot{}, false, errors.New("mana insufficient (need 20)")
			}
			hero.Mana -= 20
			target := r.findUnitLocked(act.TargetID)
			if target == nil || target.Team != playerTeam {
				target = r.findLowestAllyLocked(playerTeam)
			}
			if target == nil {
				return RoomSnapshot{}, false, errors.New("no allied unit to heal")
			}
			heal := maxInt(30, int(math.Round(float64(target.MaxHP)*0.35*spellMult)))
			if !target.Alive {
				target.Alive = true
				target.HP = heal
				target.IsRescuing = true
			} else {
				target.HP = minInt(target.MaxHP, target.HP+heal)
			}
			syncStackCount(target)
			r.pushEventLocked(BattleEvent{Type: "spell_heal", ActorID: playerID, Target: target.UnitID, Value: heal, Detail: fmt.Sprintf("【甘露回春】恢复 %s %d 气血", target.Name, heal)})

		case "spell_thunder_chain":
			if hero.Mana < 30 {
				return RoomSnapshot{}, false, errors.New("mana insufficient (need 30)")
			}
			hero.Mana -= 30
			chained := 0
			for i := range r.snap.Units {
				u := &r.snap.Units[i]
				if u.Team != playerTeam && u.Alive && chained < 2 {
					dmg := int(math.Round(float64(68+hero.HeroLevel*12) * spellMult))
					note := " [九霄引雷]"
					if u.LastElementHit == ElemWater {
						dmg = int(math.Round(float64(dmg) * 1.25))
						note = " [水雷引渡+25%]"
					}
					u.LastElementHit = ElemMetal
					r.applyDamageLocked(nil, u, dmg, true, false, note, playerID)
					chained++
				}
			}
		default:
			return RoomSnapshot{}, false, fmt.Errorf("unknown spell %q", act.SkillID)
		}

	case "end_turn", "force_end_turn":
		alreadyReady := false
		for _, id := range r.snap.ReadyPlayers {
			if id == playerID {
				alreadyReady = true
				break
			}
		}
		if !alreadyReady {
			r.snap.ReadyPlayers = append(r.snap.ReadyPlayers, playerID)
		}
		if act.Type == "force_end_turn" || len(r.players) <= 1 || len(r.snap.ReadyPlayers) >= len(r.players) {
			r.resolveRoundLocked(playerID, now)
		} else {
			r.pushEventLocked(BattleEvent{
				Type:    "turn_ready",
				ActorID: playerID,
				Value:   len(r.snap.ReadyPlayers),
				Detail:  fmt.Sprintf("已结束本回合（%d/%d 人就绪），等待队友同步结算...", len(r.snap.ReadyPlayers), len(r.players)),
			})
		}

	case "pick_skill":
		hero := r.findOverworldHeroLocked(playerID)
		for i := range r.snap.Units {
			u := &r.snap.Units[i]
			if u.OwnerID != playerID || !u.Alive {
				continue
			}
			switch act.SkillID {
			case "sk_sword_array":
				u.Attack = int(math.Round(float64(u.Attack) * 1.15))
			case "sk_phoenix_fire":
				u.CritRate = math.Min(0.85, u.CritRate+0.10)
			case "sk_jade_shield":
				u.MaxHP = int(math.Round(float64(u.MaxHP) * 1.18))
				u.HP = minInt(u.MaxHP, u.HP+int(float64(u.MaxHP)*0.25))
				syncStackCount(u)
			case "sk_wind_step":
				u.MoveRange++
			}
		}
		if act.SkillID == "sk_fortune_coin" {
			r.snap.MatchGold += 180
		} else if act.SkillID == "sk_thunder_link" && hero != nil {
			hero.MaxMana += 30
			hero.Mana = hero.MaxMana
		}
		if hero != nil {
			hero.PendingLevelUp = false
		}
		r.pushEventLocked(BattleEvent{Type: "pick_skill", ActorID: playerID, Detail: "领悟道法天赋 " + act.SkillID})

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
		if hero := r.findOverworldHeroLocked(playerID); hero != nil {
			hero.PendingLevelUp = false
		}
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
		switch chosen.ItemID {
		case "curio_crit_scroll":
			for i := range r.snap.Units {
				if r.snap.Units[i].OwnerID == playerID {
					r.snap.Units[i].CritRate = math.Min(0.85, r.snap.Units[i].CritRate+0.15)
				}
			}
		case "curio_heal_gourd":
			for i := range r.snap.Units {
				if r.snap.Units[i].OwnerID == playerID && r.snap.Units[i].Alive {
					u := &r.snap.Units[i]
					u.HP = minInt(u.MaxHP, u.HP+int(float64(u.MaxHP)*0.35))
					syncStackCount(u)
				}
			}
		case "curio_mana_tea":
			if hero := r.findOverworldHeroLocked(playerID); hero != nil {
				hero.Mana = minInt(hero.MaxMana, hero.Mana+50)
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
		syncStackCount(u)
		u.CritRate = math.Min(0.85, u.CritRate+0.25)
		u.Attack = int(math.Round(float64(u.Attack) * 1.15))
		r.pushEventLocked(BattleEvent{Type: "altar_sacrifice", ActorID: playerID, Value: costHP, Detail: "新春祈福祭坛献祭 20% 血量换取高暴击与攻击祝福"})

	case "settle_debug":
		if !r.allowDebug {
			return RoomSnapshot{}, false, errors.New("debug actions are disabled in production")
		}
		for i := range r.snap.Units {
			if r.snap.Units[i].Team == 2 {
				r.snap.Units[i].HP = 0
				r.snap.Units[i].StackCount = 0
				r.snap.Units[i].Alive = false
			}
		}

	default:
		return RoomSnapshot{}, false, fmt.Errorf("unknown action type %q", act.Type)
	}

	// Step lightweight Fast Brain awareness on player combat actions (full AI movement runs on end_turn or attack response)
	if act.Type == "attack" || act.Type == "feint_punish" || act.Type == "cast_spell" {
		r.stepFastBrainLocked(now)
	}
	justSettled := r.checkWinConditionLocked()
	return r.cloneSnapshotLocked(), justSettled, nil
}

func (r *Room) applyDamageLocked(attacker, defender *HexUnit, dmg int, isCrit, exposed bool, note, actorOwner string) {
	defender.HP -= dmg
	if defender.HP <= 0 {
		defender.HP = 0
		defender.StackCount = 0
		defender.Alive = false
		if defender.Team == 2 {
			r.snap.FeverStreak++
			goldGain := 65
			if r.snap.FeverRoundsLeft > 0 {
				goldGain *= 2
			}
			r.snap.MatchGold += goldGain
			if r.snap.FeverStreak >= 5 {
				r.snap.FeverStreak = 0
				r.snap.FeverRoundsLeft = 2
				r.snap.FeverTriggers++
				r.pushEventLocked(BattleEvent{Type: "fever_triggered", ActorID: actorOwner, Detail: "全队接力连斩狂潮 Fever 触发！（行动提速+双倍掉元宝）"})
			}
			// Grant Hero XP -> trigger interactive level-up modal
			if hero := r.findOverworldHeroLocked(actorOwner); hero != nil {
				hero.HeroXP += 60
				if hero.HeroXP >= hero.HeroLevel*100 {
					hero.HeroLevel++
					hero.PendingLevelUp = true
					r.snap.RerollsLeft = 1
					r.refreshChoicesLocked()
					r.pushEventLocked(BattleEvent{Type: "level_up", ActorID: actorOwner, Value: hero.HeroLevel, Detail: fmt.Sprintf("%s 升级至 Lv.%d，请抉择道法天赋！", hero.DisplayName, hero.HeroLevel)})
				}
			}
		}
	} else {
		syncStackCount(defender)
	}
	actorID := actorOwner
	if attacker != nil {
		actorID = attacker.UnitID
	}
	if exposed {
		note += " [破绽+35%暴击!]"
	}
	r.pushEventLocked(BattleEvent{Type: "damage", ActorID: actorID, Target: defender.UnitID, Value: dmg, Crit: isCrit || exposed, Detail: fmt.Sprintf("造成 %d 伤害%s", dmg, note)})
}

func syncStackCount(u *HexUnit) {
	if u.HP <= 0 {
		u.StackCount = 0
		return
	}
	per := maxInt(u.HPPerUnit, 1)
	u.StackCount = maxInt(1, (u.HP+per-1)/per)
}

func (r *Room) runAIRoundTurnLocked(now time.Time) {
	targets := r.buildLiveAIStateLocked(now).Targets
	macro := r.snap.MacroDirective
	for i := range r.snap.Units {
		u := &r.snap.Units[i]
		if u.Team != 2 || !u.Alive || u.OwnerID != "ai" {
			continue
		}
		ag, ok := r.aiAgents[u.UnitID]
		if !ok {
			continue
		}
		ag.Pos = ai.Vec2{X: float64(u.Q), Y: float64(u.R)}
		dec := ag.Tick20Hz(now, targets, r.snap.Hazards, &macro, r.rng)

		// Move enemy stack 1-2 hexes along Fast Brain move vector
		if dec.MoveDir.X != 0 || dec.MoveDir.Y != 0 {
			steps := minInt(2, maxInt(1, u.MoveRange/2))
			nq := clampInt(u.Q+int(math.Round(dec.MoveDir.X*float64(steps))), 0, GridWidth-1)
			nr := clampInt(u.R+int(math.Round(dec.MoveDir.Y*float64(steps))), 0, GridHeight-1)
			if !r.isHexOccupiedLocked(nq, nr, u.UnitID) {
				u.Q = nq
				u.R = nr
			}
		}

		// Feint lunge -> opens 1.2s exposed punish window if baited
		if dec.State == ai.StateFeintLunge {
			ag.OnFeintMiss(now)
			u.ExposedUntilMs = ag.ExposedUntil.UnixMilli()
			r.pushEventLocked(BattleEvent{Type: "ai_feint_exposed", ActorID: u.UnitID, Detail: u.Name + " 虚晃突进落空，露出 1.2s 破绽（反击+35%暴击）！"})
			continue
		}

		// Attack chosen player stack if within range
		if target := r.findUnitLocked(dec.TargetID); target != nil && target.Alive {
			if HexDistance(u.Q, u.R, target.Q, target.R) <= maxInt(u.AttackRange, 1) {
				isCrit := r.rng.Float64() < u.CritRate
				dmg := ComputeDamage(*u, *target, false, isCrit, 0.9+r.rng.Float64()*0.2)
				r.applyDamageLocked(u, target, dmg, isCrit, false, " [敌军进攻]", u.OwnerID)
			}
		}
	}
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

func (r *Room) PlayerTeam(playerID string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.players[playerID]
}

func (r *Room) RewardCapMult() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rewardCapMult <= 0 {
		return 1.0
	}
	return r.rewardCapMult
}

// CheckTurnDeadline auto-advances simultaneous multiplayer turns when the 35s countdown expires.
func (r *Room) CheckTurnDeadline(now time.Time) (RoomSnapshot, bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snap.Phase == "settled" || len(r.snap.ReadyPlayers) == 0 || r.snap.TurnDeadlineMs <= 0 {
		return RoomSnapshot{}, false, false
	}
	if now.UnixMilli() < r.snap.TurnDeadlineMs {
		return RoomSnapshot{}, false, false
	}
	r.resolveRoundLocked(r.snap.ReadyPlayers[0], now)
	settled := r.checkWinConditionLocked()
	return r.cloneSnapshotLocked(), settled, true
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
		if u.Team != 2 || !u.Alive || u.OwnerID != "ai" {
			continue
		}
		ag, ok := r.aiAgents[u.UnitID]
		if !ok {
			continue
		}
		ag.Pos = ai.Vec2{X: float64(u.Q), Y: float64(u.R)}
		dec := ag.Tick20Hz(now, targets, r.snap.Hazards, &macro, r.rng)
		if dec.State == ai.StateFeintLunge {
			ag.OnFeintMiss(now)
			u.ExposedUntilMs = ag.ExposedUntil.UnixMilli()
		}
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

func (r *Room) resolveRoundLocked(triggerPlayerID string, now time.Time) {
	// Burn enemies standing inside active fire hazard zones before AI acts
	for i := range r.snap.Units {
		u := &r.snap.Units[i]
		if !u.Alive || u.Team != 2 {
			continue
		}
		for _, hz := range r.snap.Hazards {
			if math.Hypot(float64(u.Q)-hz.Center.X, float64(u.R)-hz.Center.Y) <= hz.Radius {
				r.applyDamageLocked(nil, u, 28, false, false, " [火阵灼烧]", triggerPlayerID)
				break
			}
		}
	}
	r.runAIRoundTurnLocked(now)
	for i := range r.snap.Units {
		r.snap.Units[i].HasMoved = false
		r.snap.Units[i].HasActed = false
		r.snap.Units[i].Retaliated = false
		r.snap.Units[i].Defending = false
		r.snap.Units[i].Waiting = false
		r.snap.Units[i].IsRescuing = false
	}
	manaGain := 15
	if r.isBuildingBuiltLocked("spell_tower") {
		manaGain = 22
	}
	for i := range r.snap.OverworldHeroes {
		h := &r.snap.OverworldHeroes[i]
		h.Mana = minInt(h.MaxMana, h.Mana+manaGain)
	}
	r.snap.ReadyPlayers = []string{}
	r.snap.TurnDeadlineMs = now.Add(35 * time.Second).UnixMilli()
	r.snap.MatchGold += r.snap.GoldPerRound
	r.snap.Round++
	if r.snap.FeverRoundsLeft > 0 {
		r.snap.FeverRoundsLeft--
	}
	if r.enableEaster && r.snap.Round%3 == 0 {
		r.snap.MatchGold += 88
		r.pushEventLocked(BattleEvent{Type: "easter_redpacket", ActorID: "caishen", Value: 88, Detail: "🧧 趣味彩蛋【财神红包雨】：全队天降 +88 局内金元宝！"})
	}
	r.pushEventLocked(BattleEvent{Type: "new_round", ActorID: triggerPlayerID, Value: r.snap.Round, Detail: fmt.Sprintf("全员回合同步完成 → 第 %d 回合，矿脉主城产金 +%d", r.snap.Round, r.snap.GoldPerRound)})
}

func (r *Room) clearAIUnitsLocked() {
	kept := make([]HexUnit, 0, len(r.snap.Units))
	for _, u := range r.snap.Units {
		if u.OwnerID != "ai" {
			kept = append(kept, u)
		}
	}
	r.snap.Units = kept
	r.aiAgents = make(map[string]*ai.FastBrainAgent)
}

func (r *Room) spawnCampVanguardLocked() {
	r.clearAIUnitsLocked()
	vanguard := []struct {
		unit HexUnit
		pers ai.Personality
		fnt  float64
	}{
		{
			unit: HexUnit{
				UnitID: "ai_camp_1", OwnerID: "ai", Team: 2, Name: "妖卫赤羽斥候", Faction: "danxia", Tier: 3,
				Element: ElemFire, SpriteKey: "unit_danxia_phoenix", IsRanged: true, MoveRange: 3, AttackRange: 5,
				StackCount: 5, HPPerUnit: 26, Q: 9, R: 2, HP: 130, MaxHP: 130, Attack: 28, Defense: 14, ResistPct: 0.08, CritRate: 0.10, Alive: true,
			},
			pers: ai.PersonalityKiter, fnt: 0.0,
		},
		{
			unit: HexUnit{
				UnitID: "ai_camp_2", OwnerID: "ai", Team: 2, Name: "妖卫金蟾前锋", Faction: "kunlun", Tier: 3,
				Element: ElemWood, SpriteKey: "pet_golden_toad_spring", IsRanged: false, MoveRange: 4, AttackRange: 1,
				StackCount: 6, HPPerUnit: 25, Q: 8, R: 4, HP: 150, MaxHP: 150, Attack: 26, Defense: 16, ResistPct: 0.08, CritRate: 0.10, Alive: true,
			},
			pers: ai.PersonalityFlanker, fnt: 0.40,
		},
	}
	for _, e := range vanguard {
		u, pers, fnt := r.applyTemplateToEnemyLocked(e.unit, e.pers, e.fnt)
		r.snap.Units = append(r.snap.Units, u)
		r.aiAgents[u.UnitID] = &ai.FastBrainAgent{
			UnitID: u.UnitID, IsRanged: u.IsRanged, Personality: pers, FeintFreq: fnt,
			Pos: ai.Vec2{X: float64(u.Q), Y: float64(u.R)},
		}
	}
}

func (r *Room) isBuildingBuiltLocked(buildingID string) bool {
	for _, b := range r.snap.TownBuildings {
		if b.BuildingID == buildingID && b.Built {
			return true
		}
	}
	return false
}

func (r *Room) pickBestAutoTargetLocked(u *HexUnit, now time.Time) *HexUnit {
	var best *HexUnit
	bestScore := -1e9
	for i := range r.snap.Units {
		cand := &r.snap.Units[i]
		if cand.Team == u.Team || !cand.Alive {
			continue
		}
		dist := HexDistance(u.Q, u.R, cand.Q, cand.R)
		score := 20.0 - float64(dist)*2.5
		if cand.ExposedUntilMs > now.UnixMilli() {
			score += 35.0
		}
		if dist <= maxInt(u.AttackRange, 1) {
			score += 18.0
		}
		if score > bestScore {
			bestScore = score
			best = cand
		}
	}
	return best
}

func (r *Room) stepTowardHexLocked(q, row, tq, tr, maxSteps int, selfID string) (int, int) {
	bestQ, bestR := q, row
	bestDist := HexDistance(q, row, tq, tr)
	for cq := 0; cq < GridWidth; cq++ {
		for cr := 0; cr < GridHeight; cr++ {
			if HexDistance(q, row, cq, cr) > maxSteps || r.isHexOccupiedLocked(cq, cr, selfID) {
				continue
			}
			d := HexDistance(cq, cr, tq, tr)
			if d < bestDist {
				bestDist = d
				bestQ, bestR = cq, cr
			}
		}
	}
	return bestQ, bestR
}

func (r *Room) checkWinConditionLocked() bool {
	if r.settledOnce {
		return false
	}
	team1Alive, team2Alive := false, false
	for _, u := range r.snap.Units {
		if !u.Alive {
			continue
		}
		if u.Team == 1 {
			team1Alive = true
		} else if u.Team == 2 {
			team2Alive = true
		}
	}
	if !team2Alive && team1Alive {
		// Clearing Encounter 1 (Camp Vanguard) drops a Hero Artifact and returns to Overworld!
		if r.snap.EncounterStage == 1 && r.snap.Mode != "pvp_duel" && r.snap.Mode != "2v2" {
			if camp := r.findNodeLocked("node_camp"); camp != nil {
				camp.Cleared = true
				camp.OwnerTeam = 1
			}
			r.snap.EncounterStage = 2
			r.snap.MatchGold += 220
			r.snap.Artifacts = append(r.snap.Artifacts, "招财玉如意（全军攻+15%）")
			for i := range r.snap.Units {
				if r.snap.Units[i].Team == 1 && r.snap.Units[i].Alive {
					r.snap.Units[i].Attack = int(math.Round(float64(r.snap.Units[i].Attack) * 1.15))
					r.snap.Units[i].HasActed = false
				}
			}
			for i := range r.snap.OverworldHeroes {
				h := &r.snap.OverworldHeroes[i]
				if h.Team == 1 {
					h.HeroLevel++
					h.PendingLevelUp = true
					h.Mana = h.MaxMana
				}
			}
			r.snap.RerollsLeft = 1
			r.refreshChoicesLocked()
			r.spawnDefaultPVEEnemiesLocked()
			r.snap.Phase = "overworld_sync"
			r.pushEventLocked(BattleEvent{Type: "camp_cleared", ActorID: "team_1", Value: 220, Detail: "清剿秘境妖卫营！获 220 元宝、全员升级并掉落神兵【招财玉如意】，准备进军年兽大殿！"})
			return false
		}
		r.snap.Phase = "settled"
		r.snap.WinnerTeam = 1
		r.settledOnce = true
		r.pushEventLocked(BattleEvent{Type: "victory", ActorID: "team_1", Detail: "仙宗联军大捷！进入战后结算"})
		return true
	}
	if !team1Alive && team2Alive {
		r.snap.Phase = "settled"
		r.snap.WinnerTeam = 2
		r.settledOnce = true
		r.pushEventLocked(BattleEvent{Type: "defeat", ActorID: "team_2", Detail: "战局已决，进入战后结算"})
		return true
	}
	return false
}

func (r *Room) recalcGoldIncomeLocked() {
	inc := 0
	for _, n := range r.snap.OverworldNodes {
		if n.OwnerTeam == 1 {
			inc += n.GoldIncome
		}
	}
	if r.isBuildingBuiltLocked("fortune_hall") {
		inc += 140
	}
	if inc < 100 {
		inc = 100
	}
	r.snap.GoldPerRound = inc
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

func (r *Room) isHexOccupiedLocked(q, row int, ignoreUnitID string) bool {
	for _, u := range r.snap.Units {
		if u.Alive && u.UnitID != ignoreUnitID && u.Q == q && u.R == row {
			return true
		}
	}
	return false
}

func (r *Room) findNodeLocked(nodeID string) *OverworldNode {
	for i := range r.snap.OverworldNodes {
		if r.snap.OverworldNodes[i].NodeID == nodeID {
			return &r.snap.OverworldNodes[i]
		}
	}
	return nil
}

func (r *Room) findOverworldHeroLocked(playerID string) *OverworldHero {
	for i := range r.snap.OverworldHeroes {
		if r.snap.OverworldHeroes[i].PlayerID == playerID {
			return &r.snap.OverworldHeroes[i]
		}
	}
	return nil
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

func (r *Room) findLowestAllyLocked(team int) *HexUnit {
	var best *HexUnit
	bestRatio := 2.0
	for i := range r.snap.Units {
		u := &r.snap.Units[i]
		if u.Team == team {
			ratio := float64(u.HP) / float64(maxInt(u.MaxHP, 1))
			if ratio < bestRatio {
				bestRatio = ratio
				best = u
			}
		}
	}
	return best
}

func (r *Room) pushEventLocked(ev BattleEvent) {
	r.snap.RecentEvents = append(r.snap.RecentEvents, ev)
	if len(r.snap.RecentEvents) > 16 {
		r.snap.RecentEvents = r.snap.RecentEvents[len(r.snap.RecentEvents)-16:]
	}
}

func (r *Room) cloneSnapshotLocked() RoomSnapshot {
	cp := r.snap
	cp.ReadyPlayers = append([]string{}, r.snap.ReadyPlayers...)
	cp.TownBuildings = append([]TownBuilding{}, r.snap.TownBuildings...)
	cp.Artifacts = append([]string{}, r.snap.Artifacts...)
	cp.OverworldNodes = append([]OverworldNode{}, r.snap.OverworldNodes...)
	cp.OverworldHeroes = append([]OverworldHero{}, r.snap.OverworldHeroes...)
	cp.Units = append([]HexUnit{}, r.snap.Units...)
	cp.Hazards = append([]ai.HazardZone{}, r.snap.Hazards...)
	cp.LevelChoices = append([]LevelChoice{}, r.snap.LevelChoices...)
	cp.BanishedSkills = append([]string{}, r.snap.BanishedSkills...)
	cp.CurioShop = append([]CurioItem{}, r.snap.CurioShop...)
	cp.RecentEvents = append([]BattleEvent{}, r.snap.RecentEvents...)
	cp.HostDLCIDs = append([]string{}, r.snap.HostDLCIDs...)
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

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
