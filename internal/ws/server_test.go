package ws

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lhl-java/homm3-server-battle/internal/config"
	"github.com/lhl-java/homm3-server-battle/internal/game"
	"github.com/lhl-java/homm3-server-battle/internal/ticket"
)

func TestWebSocketBattleGameplayReconnectQuickSaveAndSettlement(t *testing.T) {
	var settledHits atomic.Int32
	platformMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/internal/battle/settlement" && r.Header.Get("X-Signature") != "" {
			settledHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer platformMock.Close()

	cfg := config.LoadFromEnv()
	cfg.InternalSecret = "battle-test-secret"
	cfg.PlatformCallbackURL = platformMock.URL
	cfg.FreeLLMConfigPath = "" // Use 0ms local heuristic in unit test
	cfg.MaxConnsPerIP = 2

	battleSrv := NewServer(cfg)
	ts := httptest.NewServer(battleSrv)
	defer ts.Close()

	// Verify CORS preflight.
	preReq, _ := http.NewRequest(http.MethodOptions, ts.URL+"/api/v1/battle/rooms", nil)
	preResp, err := http.DefaultClient.Do(preReq)
	if err != nil || preResp.StatusCode != http.StatusNoContent {
		t.Fatalf("CORS preflight failed: err=%v status=%v", err, preResp)
	}

	tok, err := ticket.Sign(ticket.BattleTicket{
		RoomID:          "room_e2e_1",
		PlayerID:        "p_hero_1",
		DisplayName:     "青云剑仙",
		Role:            "host",
		Mode:            "pve_coop",
		TemplateCode:    "SPRING",
		HostDLCIDs:      []string{"dlc_kunlun_secret_realm"},
		TrialCosmeticID: "skin_hero_spring_caishen",
		Nonce:           "n1",
		ExpiresUnix:     time.Now().Add(10 * time.Minute).Unix(),
	}, cfg.InternalSecret)
	if err != nil {
		t.Fatalf("sign ticket: %v", err)
	}

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws/battle?ticket=" + tok
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}

	readMsg := func(c *websocket.Conn) map[string]any {
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			var m map[string]any
			if err := c.ReadJSON(&m); err != nil {
				t.Fatalf("read ws json: %v", err)
			}
			// Ignore async slow-brain broadcast when waiting for action sync.
			if m["type"] == "macro_directive" {
				continue
			}
			return m
		}
	}

	welcome := readMsg(conn)
	if welcome["type"] != "welcome" || welcome["reconnected"] != false {
		t.Fatalf("unexpected welcome: %+v", welcome)
	}

	// Execute move, banish, skip_upgrade, buy_curio, altar_sacrifice, and attack.
	actions := []game.ClientAction{
		{Type: "move", UnitID: "hero_p_hero_1", Q: 3, R: 3},
		{Type: "banish", SkillID: "sk_sword_array"},
		{Type: "skip_upgrade"},
		{Type: "buy_curio", ItemID: "curio_crit_scroll"},
		{Type: "altar_sacrifice"},
		{Type: "attack", UnitID: "hero_p_hero_1", TargetID: "ai_boss_1"},
	}
	for _, a := range actions {
		if err := conn.WriteJSON(a); err != nil {
			t.Fatalf("write action %s: %v", a.Type, err)
		}
		syncMsg := readMsg(conn)
		if syncMsg["type"] != "state_sync" {
			t.Fatalf("expected state_sync for %s, got %+v", a.Type, syncMsg)
		}
	}

	// QuickSave and Resume over REST.
	qsResp, err := http.Post(ts.URL+"/api/v1/battle/rooms/room_e2e_1/quicksave", "application/json", nil)
	if err != nil || qsResp.StatusCode != http.StatusOK {
		t.Fatalf("quicksave failed: err=%v resp=%v", err, qsResp)
	}
	resResp, err := http.Post(ts.URL+"/api/v1/battle/rooms/room_e2e_1/resume", "application/json", nil)
	if err != nil || resResp.StatusCode != http.StatusOK {
		t.Fatalf("resume failed: err=%v resp=%v", err, resResp)
	}

	// Reconnect test: close and reconnect with same ticket -> reconnected == true.
	_ = conn.Close()
	conn2, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("reconnect dial: %v", err)
	}
	defer conn2.Close()
	reWelcome := readMsg(conn2)
	if reWelcome["reconnected"] != true {
		t.Fatalf("expected reconnected=true on reconnect, got %+v", reWelcome)
	}

	// Per-IP connection cap (MaxConnsPerIP=2): 2nd conn allowed, 3rd rejected with 429.
	conn3, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("2nd conn should succeed: %v", err)
	}
	defer conn3.Close()
	_, resp4, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil || resp4 == nil || resp4.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 3rd conn to hit per-IP cap (429), err=%v resp=%v", err, resp4)
	}

	// Trigger victory -> battle server calls platform settlement webhook asynchronously.
	if err := conn2.WriteJSON(game.ClientAction{Type: "settle_debug"}); err != nil {
		t.Fatalf("write settle_debug: %v", err)
	}
	syncEnd := readMsg(conn2)
	snapRaw, _ := json.Marshal(syncEnd["snapshot"])
	var endSnap game.RoomSnapshot
	_ = json.Unmarshal(snapRaw, &endSnap)
	if endSnap.Phase != "settled" {
		t.Fatalf("expected settled phase, got %s", endSnap.Phase)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && settledHits.Load() == 0 {
		time.Sleep(30 * time.Millisecond)
	}
	if settledHits.Load() == 0 {
		t.Fatal("expected battle server to invoke signed platform settlement callback")
	}
}
