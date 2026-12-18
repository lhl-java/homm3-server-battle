package ai

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFastBrainInertiaHazardDelayJitterAndFeintPunish(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	base := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

	ag := &FastBrainAgent{
		UnitID:      "ai_1",
		IsRanged:    true,
		Personality: PersonalityKiter,
		Pos:         Vec2{X: 0, Y: 0},
	}
	t1 := TargetSnapshot{UnitID: "p1", Pos: Vec2{X: 5, Y: 0}, HPRatio: 0.4, Alive: true}
	t2 := TargetSnapshot{UnitID: "p2", Pos: Vec2{X: 3, Y: 0}, HPRatio: 0.9, Alive: true}

	// Lock onto p1 (low HP).
	dec1 := ag.Tick20Hz(base, []TargetSnapshot{t1, t2}, nil, nil, rng)
	if dec1.TargetID != "p1" {
		t.Fatalf("expected initial target p1, got %s", dec1.TargetID)
	}
	// Verify ±7° aim jitter stays strictly within bounds around 0° (target straight east).
	if math.Abs(dec1.AimAngleDeg) > LeadJitterMaxDeg+0.01 {
		t.Fatalf("aim jitter exceeded ±7°: got %.2f°", dec1.AimAngleDeg)
	}

	// 300ms later, even if p2 drops lower, 1.0s inertia keeps lock on p1.
	t2Low := TargetSnapshot{UnitID: "p2", Pos: Vec2{X: 2, Y: 0}, HPRatio: 0.1, Alive: true}
	dec2 := ag.Tick20Hz(base.Add(300*time.Millisecond), []TargetSnapshot{t1, t2Low}, nil, nil, rng)
	if dec2.TargetID != "p1" {
		t.Fatalf("expected 1.0s target inertia to keep p1, got %s", dec2.TargetID)
	}

	// Persistent AoE hazard: must NOT evade at 200ms, MUST evade at >= 400ms.
	hz := []HazardZone{{ID: "hz1", Center: Vec2{X: 0, Y: 0}, Radius: 2.0}}
	decHzEarly := ag.Tick20Hz(base.Add(500*time.Millisecond), []TargetSnapshot{t1}, hz, nil, rng)
	if decHzEarly.State == StateEvadeHazard {
		t.Fatal("AI evaded hazard instantly without 0.4s human reaction delay")
	}
	decHzAfter := ag.Tick20Hz(base.Add(950*time.Millisecond), []TargetSnapshot{t1}, hz, nil, rng)
	if decHzAfter.State != StateEvadeHazard {
		t.Fatalf("expected StateEvadeHazard after 0.4s delay, got %s", decHzAfter.State)
	}

	// Feint miss -> 1.2s exposed vulnerable window with +35% crit bonus.
	melee := &FastBrainAgent{UnitID: "boss", IsRanged: false, Personality: PersonalityFeinter, FeintFreq: 0.8}
	melee.OnFeintMiss(base)
	decExp := melee.Tick20Hz(base.Add(600*time.Millisecond), []TargetSnapshot{t1}, nil, nil, rng)
	if !decExp.IsExposed || decExp.CritBonusTaken != FeintPunishCritBonus {
		t.Fatalf("expected exposed punish +0.35 crit within 1.2s, got %+v", decExp)
	}
	decAfter := melee.Tick20Hz(base.Add(1300*time.Millisecond), []TargetSnapshot{t1}, nil, nil, rng)
	if decAfter.IsExposed {
		t.Fatal("expected exposed window to end after 1.2s")
	}
}

func TestSlowBrainSanitizeFreeValidationStaleInterceptorAnd429Failover(t *testing.T) {
	// 1. Strip <think> and Markdown code fences.
	raw := "<think>internal chain of thought</think>\n```json\n{\"directive\":\"flank_archers\",\"focus_target_id\":\"p2\",\"boss_bark\":\"切后排！\"}\n```"
	cleaned := SanitizeLLMOutput(raw)
	var parsed MacroDirective
	if err := json.Unmarshal([]byte(cleaned), &parsed); err != nil || parsed.Directive != "flank_archers" {
		t.Fatalf("SanitizeLLMOutput failed: cleaned=%q err=%v", cleaned, err)
	}

	// 2. Enforce :free suffix & allowlist.
	orSpec := ProviderSpec{ID: "openrouter-free", RequireSuffix: ":free"}
	if err := ValidateFreeModel(orSpec, "openai/gpt-4o"); err == nil {
		t.Fatal("expected paid model without :free suffix to be rejected")
	}
	if err := ValidateFreeModel(orSpec, "deepseek/deepseek-r1:free"); err != nil {
		t.Fatalf("expected :free model to pass: %v", err)
	}

	// 3. Stale & Battle-State-Mutation Interceptor.
	now := time.Now()
	if _, ok := ValidateDirectiveAgainstLiveState(MacroDirective{ExpiresAtUnix: now.Add(-1 * time.Second).Unix()}, LiveBattleState{Now: now}); ok {
		t.Fatal("expected expired TTL directive to be dropped")
	}
	liveNoRescue := LiveBattleState{
		Now:             now,
		AnyActiveRescue: false,
		Targets: []TargetSnapshot{
			{UnitID: "p1", Alive: false, HPRatio: 0},
			{UnitID: "p2", Alive: true, HPRatio: 0.85},
		},
	}
	d1, ok := ValidateDirectiveAgainstLiveState(MacroDirective{
		Directive: "hunt_rescuer", FocusTargetID: "p1", ExpiresAtUnix: now.Add(15 * time.Second).Unix(),
	}, liveNoRescue)
	if !ok || d1.Directive == "hunt_rescuer" || d1.FocusTargetID != "p2" {
		t.Fatalf("expected rescue-ended cancel and downed retarget to p2, got %+v", d1)
	}
	d2, ok := ValidateDirectiveAgainstLiveState(MacroDirective{
		Directive: "all_in_burst", FocusTargetID: "p2", ExpiresAtUnix: now.Add(15 * time.Second).Unix(),
	}, liveNoRescue)
	if !ok || d2.Directive == "all_in_burst" {
		t.Fatalf("expected healed target (0.85 > 0.55) to cancel all_in_burst, got %+v", d2)
	}

	// 4. Mock 429 cooldown failover from Provider 1 -> Provider 2 with model="auto".
	p1Calls := 0
	p1Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "llama-3.3-70b-versatile"}}})
			return
		}
		p1Calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer p1Srv.Close()

	p2Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"id": "deepseek/r1:free"}, {"id": "paid/gpt-5"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "<think>plan</think>```json\n{\"directive\":\"flank_archers\",\"focus_target_id\":\"p2\",\"boss_bark\":\"新春演武，绕后破阵！\"}\n```"}},
			},
		})
	}))
	defer p2Srv.Close()

	cfgFile := filepath.Join(t.TempDir(), "providers.json")
	cfgObj := ProviderRegistryConfig{SchemaVersion: 1}
	cfgObj.MacroDirective.TTLSeconds = 18
	cfgObj.MacroDirective.RequestTimeoutMs = 2000
	cfgObj.MacroDirective.CooldownOn429Seconds = 120
	cfgObj.Providers = []ProviderSpec{
		{ID: "mock-p1", Priority: 1, BaseURL: p1Srv.URL, APIKeyEnv: "TEST_MOCK_P1_KEY", Model: "auto", ModelsEndpoint: "/models", FreeModelAllowlistExpr: "llama"},
		{ID: "mock-p2", Priority: 2, BaseURL: p2Srv.URL, APIKeyEnv: "TEST_MOCK_P2_KEY", Model: "auto", ModelsEndpoint: "/models", RequireSuffix: ":free"},
	}
	rawCfg, _ := json.Marshal(cfgObj)
	_ = os.WriteFile(cfgFile, rawCfg, 0o644)
	t.Setenv("TEST_MOCK_P1_KEY", "k1")
	t.Setenv("TEST_MOCK_P2_KEY", "k2")

	sb := NewSlowBrain(cfgFile)
	got := sb.RequestDirective(context.Background(), true, liveNoRescue)
	if got.Source != "mock-p2" || got.Model != "deepseek/r1:free" {
		t.Fatalf("expected 429 failover to mock-p2 deepseek/r1:free, got %+v", got)
	}
	// Second call must skip mock-p1 due to 120s cooldown.
	_ = sb.RequestDirective(context.Background(), true, liveNoRescue)
	if p1Calls != 1 {
		t.Fatalf("expected mock-p1 to stay in 429 cooldown (1 call total), got %d", p1Calls)
	}

	// 5. Zero-latency local heuristic fallback when LLM disabled.
	fb := sb.RequestDirective(context.Background(), false, liveNoRescue)
	if fb.Source != "local_heuristic_strategist" {
		t.Fatalf("expected local heuristic fallback, got %+v", fb)
	}
}
