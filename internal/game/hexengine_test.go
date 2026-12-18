package game

import (
	"testing"
	"time"

	"github.com/lhl-java/homm3-server-battle/internal/ticket"
)

func TestFullMobileMultiplayerGameplayFlow(t *testing.T) {
	now := time.Now()

	// 1. Co-op 2-player Overworld + 4-faction army + Spells + AI End-Turn + Pick Skill
	rm := NewRoom("room_gp_1", "pve_coop", "SPRING", []string{"dlc_kunlun_secret_realm"}, nil)
	snap, _ := rm.AddOrReconnectPlayer("p1", "青云剑仙", "skin_hero_spring_caishen")
	if len(snap.OverworldNodes) != 7 || len(snap.Units) < 6 {
		t.Fatalf("expected 7 overworld nodes and 3 player + 3 AI stacks, got nodes=%d units=%d", len(snap.OverworldNodes), len(snap.Units))
	}
	_, _ = rm.AddOrReconnectPlayer("p2", "丹霞仙子", "")

	// Switch p2 faction to danxia -> spawns ZhuQue Phoenix
	sFac, _, err := rm.HandleAction("p2", ClientAction{Type: "select_faction", Faction: "danxia"}, now)
	if err != nil {
		t.Fatalf("select_faction: %v", err)
	}
	foundPhoenix := false
	for _, u := range sFac.Units {
		if u.OwnerID == "p2" && u.SpriteKey == "unit_danxia_phoenix" {
			foundPhoenix = true
		}
	}
	if !foundPhoenix {
		t.Fatal("expected danxia faction to spawn unit_danxia_phoenix stack")
	}

	// Capture Overworld mine -> increases MatchGold & GoldPerRound
	sMine, _, err := rm.HandleAction("p1", ClientAction{Type: "overworld_move", NodeID: "node_mine_n"}, now)
	if err != nil || sMine.GoldPerRound <= 100 {
		t.Fatalf("expected mine capture to raise GoldPerRound > 100, got %d err=%v", sMine.GoldPerRound, err)
	}

	// Recruit troops at town
	sRec, _, err := rm.HandleAction("p1", ClientAction{Type: "recruit_stack", UnitID: "hero_p1"}, now)
	if err != nil {
		t.Fatalf("recruit_stack: %v", err)
	}
	if sRec.MatchGold >= sMine.MatchGold {
		t.Fatal("expected recruit_stack to spend match gold")
	}

	// Build Town Fortune Hall -> raises GoldPerRound by +140
	goldRateBefore := sRec.GoldPerRound
	sTown, _, err := rm.HandleAction("p1", ClientAction{Type: "build_town", BuildingID: "fortune_hall"}, now)
	if err != nil || sTown.GoldPerRound != goldRateBefore+140 {
		t.Fatalf("expected fortune_hall to raise GoldPerRound by 140, err=%v before=%d after=%d", err, goldRateBefore, sTown.GoldPerRound)
	}

	// Defend, Wait, Emote, and Mobile Auto-Turn
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "defend", UnitID: "hero_p1_front"}, now); err != nil {
		t.Fatalf("defend: %v", err)
	}
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "wait", UnitID: "hero_p1_ranged"}, now); err != nil {
		t.Fatalf("wait: %v", err)
	}
	sEmote, _, err := rm.HandleAction("p2", ClientAction{Type: "emote", EmoteID: "focus_boss"}, now)
	if err != nil || sEmote.LastEmote == "" {
		t.Fatalf("emote: err=%v last=%q", err, sEmote.LastEmote)
	}
	if _, _, err := rm.HandleAction("p2", ClientAction{Type: "auto_turn"}, now); err != nil {
		t.Fatalf("auto_turn: %v", err)
	}

	// Cast Fire Rain spell -> adds persistent AoE hazard zone
	hazBefore := len(sEmote.Hazards)
	sSpell, _, err := rm.HandleAction("p1", ClientAction{Type: "cast_spell", SkillID: "spell_fire_rain", Q: 9, R: 3}, now)
	if err != nil || len(sSpell.Hazards) <= hazBefore {
		t.Fatalf("expected spell_fire_rain to spawn hazard, err=%v before=%d after=%d", err, hazBefore, len(sSpell.Hazards))
	}

	// Cast Thunder Chain & Jade Heal
	if _, _, err := rm.HandleAction("p2", ClientAction{Type: "cast_spell", SkillID: "spell_thunder_chain"}, now); err != nil {
		t.Fatalf("spell_thunder_chain: %v", err)
	}
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "cast_spell", SkillID: "spell_jade_heal", TargetID: "hero_p1"}, now); err != nil {
		t.Fatalf("spell_jade_heal: %v", err)
	}

	// Multiplayer Simultaneous Turn Ready-Check: P1 ready -> waits (1/2), P2 ready -> advances round!
	sReady1, _, err := rm.HandleAction("p1", ClientAction{Type: "end_turn"}, now)
	if err != nil || sReady1.Round != sSpell.Round || len(sReady1.ReadyPlayers) != 1 {
		t.Fatalf("expected p1 end_turn to wait for p2 (1/2 ready), err=%v round=%d ready=%v", err, sReady1.Round, sReady1.ReadyPlayers)
	}
	sTurn, _, err := rm.HandleAction("p2", ClientAction{Type: "end_turn"}, now)
	if err != nil || sTurn.Round <= sSpell.Round || len(sTurn.ReadyPlayers) != 0 {
		t.Fatalf("expected p2 end_turn to advance round and reset ready list, err=%v before=%d after=%d ready=%v", err, sSpell.Round, sTurn.Round, sTurn.ReadyPlayers)
	}

	// Pick skill talent
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "pick_skill", SkillID: "sk_sword_array"}, now); err != nil {
		t.Fatalf("pick_skill: %v", err)
	}

	// 2. Camp Vanguard -> Clear -> Artifact Drop + Overworld Sync -> Boss Encounter
	campRm := NewRoom("room_camp_1", "pve_coop", "", nil, nil)
	_, _ = campRm.AddOrReconnectPlayer("solo1", "蓬莱仙君", "")
	sCamp, _, err := campRm.HandleAction("solo1", ClientAction{Type: "overworld_move", NodeID: "node_camp"}, now)
	if err != nil || sCamp.EncounterStage != 1 {
		t.Fatalf("expected camp encounter stage 1, err=%v stage=%d", err, sCamp.EncounterStage)
	}
	sCleared, settled, err := campRm.HandleAction("solo1", ClientAction{Type: "settle_debug"}, now)
	if err != nil || settled || len(sCleared.Artifacts) != 1 || sCleared.Phase != "overworld_sync" {
		t.Fatalf("expected camp clear to drop artifact & return to overworld_sync without settling match, err=%v settled=%v artifacts=%v phase=%s", err, settled, sCleared.Artifacts, sCleared.Phase)
	}

	// 3. PvP Duel mode assigns Player 1 -> Team 1 and Player 2 -> Team 2
	pvp := NewRoom("room_pvp_1", "pvp_duel", "", nil, nil)
	_, _ = pvp.AddOrReconnectPlayer("a1", "青云甲", "")
	sPvp, _ := pvp.AddOrReconnectPlayer("b1", "昆仑乙", "")
	t1, t2 := 0, 0
	for _, u := range sPvp.Units {
		if u.Team == 1 {
			t1++
		} else if u.Team == 2 {
			t2++
		}
	}
	if t1 != 3 || t2 != 3 {
		t.Fatalf("expected 3 stacks per team in pvp_duel, got t1=%d t2=%d", t1, t2)
	}
}

func TestCustomPVETemplateAppliedAndAuthoritativeAntiCheat(t *testing.T) {
	now := time.Now()
	tpl := &ticket.PVETemplateParams{
		Code:          "FAST99",
		Name:          "高压拟人测试局",
		Personality:   "disruptor",
		HPMult:        2.0,
		SpeedMult:     1.5,
		SpawnRateMult: 1.5,
		FeintFreq:     0.9,
		EnableLLM:     false,
		EnableEaster:  true,
		RewardCapMult: 0.75,
	}
	rm := NewRoomWithOptions("room_tpl_1", "pve_coop", "FAST99", tpl, nil, nil, false)
	snap, _ := rm.AddOrReconnectPlayer("p1", "昆仑仙君", "")

	// Verify template hp_mult (2.0) and spawn_rate_mult (1.5) actually scaled the Boss (default 2*210=420 -> 3*420=1260)
	var boss *HexUnit
	for i := range snap.Units {
		if snap.Units[i].UnitID == "ai_boss_1" {
			boss = &snap.Units[i]
			break
		}
	}
	if boss == nil || boss.MaxHP < 1200 || boss.MoveRange <= 4 {
		t.Fatalf("expected custom PVE template to scale boss HP & move range, got %+v", boss)
	}
	if rm.RewardCapMult() != 0.75 {
		t.Fatalf("expected RewardCapMult=0.75, got %v", rm.RewardCapMult())
	}

	// Debug settlement MUST be blocked when allowDebug=false (prod)
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "settle_debug"}, now); err == nil {
		t.Fatal("expected settle_debug rejected when allowDebug=false")
	}

	// Authoritative range check: melee hero at (1,3) cannot attack boss at (9,3)
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "attack", UnitID: "hero_p1", TargetID: "ai_boss_1"}, now); err == nil {
		t.Fatal("expected out-of-range melee attack to be rejected by server")
	}

	// Authoritative move-once check: ranged unit at (0,1) moves to (3,2) (dist=3 <= 3), second move in same turn rejected
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "move", UnitID: "hero_p1_ranged", Q: 3, R: 2}, now); err != nil {
		t.Fatalf("first ranged move failed: %v", err)
	}
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "move", UnitID: "hero_p1_ranged", Q: 4, R: 2}, now); err == nil {
		t.Fatal("expected second move in same round to be rejected")
	}

	// Ranged unit at (3,2) attacks ai_flanker_1 at (8,5) (hex dist=6 <= 6) -> succeeds once, second attack rejected!
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "attack", UnitID: "hero_p1_ranged", TargetID: "ai_flanker_1"}, now); err != nil {
		t.Fatalf("valid ranged attack failed: %v", err)
	}
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "attack", UnitID: "hero_p1_ranged", TargetID: "ai_flanker_1"}, now); err == nil {
		t.Fatal("expected second attack by already-acted unit in same round to be rejected")
	}

	// Advance to round 3 with EnableEaster=true -> triggers 财神红包雨 (+88 gold)
	_, _, _ = rm.HandleAction("p1", ClientAction{Type: "end_turn"}, now)
	sR3, _, err := rm.HandleAction("p1", ClientAction{Type: "end_turn"}, now)
	if err != nil {
		t.Fatalf("advance to round 3 failed: %v", err)
	}
	foundEaster := false
	for _, ev := range sR3.RecentEvents {
		if ev.Type == "easter_redpacket" {
			foundEaster = true
		}
	}
	if !foundEaster {
		t.Fatalf("expected easter_redpacket event on round 3 when EnableEaster=true, events=%+v", sR3.RecentEvents)
	}
}
