package game

import (
	"testing"
	"time"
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

	// Cast Fire Rain spell -> adds persistent AoE hazard zone
	hazBefore := len(sRec.Hazards)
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

	// End Turn -> AI Fast Brain steps on hex grid & round increments
	sTurn, _, err := rm.HandleAction("p1", ClientAction{Type: "end_turn"}, now)
	if err != nil || sTurn.Round <= sSpell.Round {
		t.Fatalf("expected end_turn to advance round, err=%v before=%d after=%d", err, sSpell.Round, sTurn.Round)
	}

	// Pick skill talent
	if _, _, err := rm.HandleAction("p1", ClientAction{Type: "pick_skill", SkillID: "sk_sword_array"}, now); err != nil {
		t.Fatalf("pick_skill: %v", err)
	}

	// 2. PvP Duel mode assigns Player 1 -> Team 1 and Player 2 -> Team 2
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
