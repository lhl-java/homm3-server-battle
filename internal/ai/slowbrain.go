package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type ProviderSpec struct {
	ID                     string   `json:"id"`
	Priority               int      `json:"priority"`
	BaseURL                string   `json:"base_url"`
	APIKeyEnv              string   `json:"api_key_env"`
	Model                  string   `json:"model"`
	ModelsEndpoint         string   `json:"models_endpoint"`
	RequireSuffix          string   `json:"require_suffix"`
	FreeModelAllowlistExpr string   `json:"free_model_allowlist_regex"`
	PreferredOrder         []string `json:"preferred_order"`
}

type ProviderRegistryConfig struct {
	SchemaVersion int `json:"schema_version"`
	HotReload     struct {
		WatchMtimeSeconds  int  `json:"watch_mtime_seconds"`
		EnforceFreeOnly    bool `json:"enforce_free_only"`
		StripThinkTags     bool `json:"strip_think_tags"`
		StripMarkdownFence bool `json:"strip_markdown_fences"`
	} `json:"hot_reload"`
	MacroDirective struct {
		TTLSeconds           int      `json:"ttl_seconds"`
		RequestTimeoutMs     int      `json:"request_timeout_ms"`
		CooldownOn429Seconds int      `json:"cooldown_on_429_seconds"`
		FallbackMode         string   `json:"fallback_mode"`
		StaleStateGuards     []string `json:"stale_state_guards"`
	} `json:"macro_directive"`
	Providers []ProviderSpec `json:"providers"`
}

type MacroDirective struct {
	Directive     string `json:"directive"` // press_mine | flank_archers | hunt_rescuer | all_in_burst | hold_formation
	FocusTargetID string `json:"focus_target_id"`
	BossBark      string `json:"boss_bark"`
	Source        string `json:"source"` // provider id or local_heuristic_strategist
	Model         string `json:"model"`
	IssuedAtUnix  int64  `json:"issued_at_unix"`
	ExpiresAtUnix int64  `json:"expires_at_unix"`
	InterceptNote string `json:"intercept_note,omitempty"`
}

type LiveBattleState struct {
	Now             time.Time
	Targets         []TargetSnapshot
	AnyActiveRescue bool
	HealThreshold   float64 // default 0.55; cancels all_in_burst if focus target healed above this
}

type SlowBrain struct {
	mu               sync.Mutex
	configPath       string
	lastMtime        time.Time
	lastRemoteFetch  time.Time
	cfg              ProviderRegistryConfig
	cooldowns        map[string]time.Time
	cachedModels     map[string]string
	httpClient       *http.Client
}

var (
	thinkTagRe      = regexp.MustCompile(`(?is)<think>.*?</think>`)
	markdownFenceRe = regexp.MustCompile("(?s)```(?:json)?\\s*(.*?)\\s*```")
)

func NewSlowBrain(configPath string) *SlowBrain {
	sb := &SlowBrain{
		configPath:   configPath,
		cooldowns:    make(map[string]time.Time),
		cachedModels: make(map[string]string),
		httpClient:   &http.Client{Timeout: 4500 * time.Millisecond},
	}
	_ = sb.ReloadIfChanged()
	return sb
}

// ReloadIfChanged checks file mtime and optional FREE_LLM_MANIFEST_URL to hot-reload without restart.
func (sb *SlowBrain) ReloadIfChanged() error {
	if manifestURL := strings.TrimSpace(os.Getenv("FREE_LLM_MANIFEST_URL")); manifestURL != "" {
		sb.mu.Lock()
		due := time.Since(sb.lastRemoteFetch) >= 5*time.Minute
		if due {
			sb.lastRemoteFetch = time.Now()
		}
		sb.mu.Unlock()
		if due {
			if err := sb.loadRemoteManifest(manifestURL); err == nil {
				return nil
			}
		}
	}
	if sb.configPath == "" {
		return nil
	}
	info, err := os.Stat(sb.configPath)
	if err != nil {
		return err
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if !info.ModTime().After(sb.lastMtime) {
		return nil
	}
	raw, err := os.ReadFile(sb.configPath)
	if err != nil {
		return err
	}
	if err := sb.applyConfigLocked(raw); err != nil {
		return err
	}
	sb.lastMtime = info.ModTime()
	return nil
}

func (sb *SlowBrain) loadRemoteManifest(manifestURL string) error {
	resp, err := sb.httpClient.Get(manifestURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("remote manifest status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return err
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.applyConfigLocked(raw)
}

func (sb *SlowBrain) applyConfigLocked(raw []byte) error {
	var parsed ProviderRegistryConfig
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	sort.Slice(parsed.Providers, func(i, j int) bool {
		return parsed.Providers[i].Priority < parsed.Providers[j].Priority
	})
	if parsed.MacroDirective.TTLSeconds <= 0 {
		parsed.MacroDirective.TTLSeconds = 18
	}
	if parsed.MacroDirective.CooldownOn429Seconds <= 0 {
		parsed.MacroDirective.CooldownOn429Seconds = 120
	}
	if parsed.MacroDirective.RequestTimeoutMs > 0 {
		sb.httpClient.Timeout = time.Duration(parsed.MacroDirective.RequestTimeoutMs) * time.Millisecond
	}
	sb.cfg = parsed
	sb.cachedModels = make(map[string]string)
	return nil
}

// RequestDirectiveAsync tries configured free LLM providers in priority order;
// falls back with 0 latency to local heuristic strategist if none are available or all rate-limited.
func (sb *SlowBrain) RequestDirective(ctx context.Context, enableLLM bool, live LiveBattleState) MacroDirective {
	_ = sb.ReloadIfChanged()
	now := live.Now
	if now.IsZero() {
		now = time.Now()
	}

	if enableLLM {
		sb.mu.Lock()
		providers := append([]ProviderSpec(nil), sb.cfg.Providers...)
		ttl := time.Duration(maxInt(sb.cfg.MacroDirective.TTLSeconds, 18)) * time.Second
		cdDur := time.Duration(maxInt(sb.cfg.MacroDirective.CooldownOn429Seconds, 120)) * time.Second
		sb.mu.Unlock()

		for _, p := range providers {
			if sb.isCoolingDown(p.ID, now) {
				continue
			}
			apiKey := ""
			if p.APIKeyEnv != "" {
				apiKey = strings.TrimSpace(os.Getenv(p.APIKeyEnv))
				if apiKey == "" {
					continue // Skip unconfigured remote provider immediately (0ms)
				}
			} else if p.ID == "ollama-local" && os.Getenv("ENABLE_OLLAMA_LOCAL") != "true" {
				continue // Avoid 4s localhost timeout unless operator opted in
			}

			model, err := sb.resolveFreeModel(ctx, p, apiKey)
			if err != nil {
				continue
			}
			dir, statusCode, err := sb.callChatCompletion(ctx, p, apiKey, model, live, now, ttl)
			if statusCode == http.StatusTooManyRequests {
				sb.markCooldown(p.ID, now.Add(cdDur))
				continue
			}
			if err == nil {
				validated, ok := ValidateDirectiveAgainstLiveState(dir, live)
				if ok {
					return validated
				}
			}
		}
	}

	// Zero-latency local heuristic strategist fallback.
	return LocalHeuristicDirective(live)
}

func (sb *SlowBrain) resolveFreeModel(ctx context.Context, p ProviderSpec, apiKey string) (string, error) {
	if p.Model != "" && strings.ToLower(p.Model) != "auto" {
		if err := ValidateFreeModel(p, p.Model); err != nil {
			return "", err
		}
		return p.Model, nil
	}
	sb.mu.Lock()
	if cached, ok := sb.cachedModels[p.ID]; ok {
		sb.mu.Unlock()
		return cached, nil
	}
	sb.mu.Unlock()

	ep := p.ModelsEndpoint
	if ep == "" {
		ep = "/models"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(p.BaseURL, "/")+ep, nil)
	if err != nil {
		return "", err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := sb.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("models endpoint status %d", resp.StatusCode)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&body); err != nil {
		return "", err
	}
	var allowed []string
	for _, m := range body.Data {
		if ValidateFreeModel(p, m.ID) == nil {
			allowed = append(allowed, m.ID)
		}
	}
	picked := PickBestModel(allowed, p.PreferredOrder)
	if picked == "" {
		return "", errors.New("no free model matched allowlist")
	}
	sb.mu.Lock()
	sb.cachedModels[p.ID] = picked
	sb.mu.Unlock()
	return picked, nil
}

// ValidateFreeModel enforces free-only suffix and allowlist regex constraints.
func ValidateFreeModel(p ProviderSpec, modelID string) error {
	m := strings.TrimSpace(modelID)
	if m == "" {
		return errors.New("empty model id")
	}
	if p.RequireSuffix != "" && !strings.HasSuffix(m, p.RequireSuffix) {
		return fmt.Errorf("model %q rejected: missing required free suffix %q", m, p.RequireSuffix)
	}
	if p.FreeModelAllowlistExpr != "" {
		re, err := regexp.Compile("(?i)" + p.FreeModelAllowlistExpr)
		if err != nil {
			return err
		}
		if !re.MatchString(m) {
			return fmt.Errorf("model %q rejected by free allowlist", m)
		}
	}
	return nil
}

func PickBestModel(candidates, preferredOrder []string) string {
	for _, pref := range preferredOrder {
		lp := strings.ToLower(pref)
		for _, c := range candidates {
			if strings.Contains(strings.ToLower(c), lp) {
				return c
			}
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

func (sb *SlowBrain) callChatCompletion(ctx context.Context, p ProviderSpec, apiKey, model string, live LiveBattleState, now time.Time, ttl time.Duration) (MacroDirective, int, error) {
	prompt := fmt.Sprintf("You are a Daoist Spring Festival hex-tactics boss strategist. Return compact JSON {\"directive\":\"press_mine|flank_archers|hunt_rescuer|all_in_burst|hold_formation\",\"focus_target_id\":\"...\",\"boss_bark\":\"short Chinese line\"}. ActiveRescue=%v Targets=%d.",
		live.AnyActiveRescue, len(live.Targets))
	payload := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": "system", "content": "Output valid JSON only."},
			{"role": "user", "content": prompt},
		},
		"temperature": 0.4,
		"max_tokens":  160,
	}
	rawBody, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/chat/completions", bytes.NewReader(rawBody))
	if err != nil {
		return MacroDirective{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := sb.httpClient.Do(req)
	if err != nil {
		return MacroDirective{}, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return MacroDirective{}, resp.StatusCode, fmt.Errorf("status %d", resp.StatusCode)
	}
	var chatResp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&chatResp); err != nil {
		return MacroDirective{}, resp.StatusCode, err
	}
	if len(chatResp.Choices) == 0 {
		return MacroDirective{}, resp.StatusCode, errors.New("empty choices")
	}
	cleaned := SanitizeLLMOutput(chatResp.Choices[0].Message.Content)
	var out MacroDirective
	if err := json.Unmarshal([]byte(cleaned), &out); err != nil {
		return MacroDirective{}, resp.StatusCode, err
	}
	out.Source = p.ID
	out.Model = model
	out.IssuedAtUnix = now.Unix()
	out.ExpiresAtUnix = now.Add(ttl).Unix()
	return out, resp.StatusCode, nil
}

// SanitizeLLMOutput strips <think>...</think> reasoning blocks and Markdown code fences.
func SanitizeLLMOutput(raw string) string {
	s := thinkTagRe.ReplaceAllString(raw, "")
	s = strings.TrimSpace(s)
	if m := markdownFenceRe.FindStringSubmatch(s); len(m) == 2 {
		s = strings.TrimSpace(m[1])
	}
	return s
}

// ValidateDirectiveAgainstLiveState implements the Stale & Battle-State-Mutation Interceptor:
// 1. Drops expired TTL directives
// 2. Cancels hunt_rescuer when rescue has already ended
// 3. Cancels all_in_burst if focus target healed above threshold (0.55)
// 4. Retargets to an alive player if focus target was downed
func ValidateDirectiveAgainstLiveState(dir MacroDirective, live LiveBattleState) (MacroDirective, bool) {
	now := live.Now
	if now.IsZero() {
		now = time.Now()
	}
	if dir.ExpiresAtUnix > 0 && now.Unix() > dir.ExpiresAtUnix {
		return MacroDirective{}, false // Drop stale expired directive
	}
	healThr := live.HealThreshold
	if healThr <= 0 {
		healThr = 0.55
	}

	var focus *TargetSnapshot
	var firstAlive *TargetSnapshot
	for i := range live.Targets {
		t := &live.Targets[i]
		if t.Alive && firstAlive == nil {
			firstAlive = t
		}
		if t.UnitID == dir.FocusTargetID {
			focus = t
		}
	}

	if dir.Directive == "hunt_rescuer" && !live.AnyActiveRescue {
		dir.Directive = "hold_formation"
		dir.InterceptNote = "intercepted: rescue already ended"
	}

	if focus != nil && !focus.Alive {
		if firstAlive != nil {
			dir.FocusTargetID = firstAlive.UnitID
			dir.InterceptNote = "intercepted: retargeted to alive unit"
		} else {
			return MacroDirective{}, false
		}
	}

	if dir.Directive == "all_in_burst" && focus != nil && focus.Alive && focus.HPRatio > healThr {
		dir.Directive = "flank_archers"
		dir.InterceptNote = "intercepted: focus target healed above threshold"
	}
	return dir, true
}

func LocalHeuristicDirective(live LiveBattleState) MacroDirective {
	now := live.Now
	if now.IsZero() {
		now = time.Now()
	}
	d := MacroDirective{
		Directive:     "hold_formation",
		BossBark:      "新春福地，诸位道友且接我五行连阵！",
		Source:        "local_heuristic_strategist",
		Model:         "heuristic-v1",
		IssuedAtUnix:  now.Unix(),
		ExpiresAtUnix: now.Add(16 * time.Second).Unix(),
	}
	for _, t := range live.Targets {
		if !t.Alive {
			continue
		}
		if t.IsRescuing {
			d.Directive = "hunt_rescuer"
			d.FocusTargetID = t.UnitID
			d.BossBark = "想趁机救人？休想越过聚宝阵线！"
			return d
		}
		if t.HPRatio < 0.35 {
			d.Directive = "all_in_burst"
			d.FocusTargetID = t.UnitID
			d.BossBark = "气血已损，集中丹火压阵！"
			return d
		}
		if t.IsRanged && d.FocusTargetID == "" {
			d.Directive = "flank_archers"
			d.FocusTargetID = t.UnitID
			d.BossBark = "剑修绕翼，莫让后排道童安稳施法！"
		}
	}
	if d.FocusTargetID == "" {
		for _, t := range live.Targets {
			if t.Alive {
				d.FocusTargetID = t.UnitID
				break
			}
		}
	}
	return d
}

func (sb *SlowBrain) isCoolingDown(id string, now time.Time) bool {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	until, ok := sb.cooldowns[id]
	return ok && now.Before(until)
}

func (sb *SlowBrain) markCooldown(id string, until time.Time) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	sb.cooldowns[id] = until
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
