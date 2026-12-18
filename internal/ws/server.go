package ws

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lhl-java/homm3-server-battle/internal/ai"
	"github.com/lhl-java/homm3-server-battle/internal/config"
	"github.com/lhl-java/homm3-server-battle/internal/game"
	"github.com/lhl-java/homm3-server-battle/internal/ticket"
)

type wsPeer struct {
	conn     *websocket.Conn
	playerID string
	writeMu  sync.Mutex
}

func (p *wsPeer) writeJSON(v any) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.conn.WriteJSON(v)
}

func (p *wsPeer) writeRaw(raw []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return p.conn.WriteMessage(websocket.TextMessage, raw)
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	rps     float64
	burst   float64
	buckets map[string]*tokenBucket
}

func newRateLimiter(rps float64) *rateLimiter {
	if rps <= 0 {
		rps = 30
	}
	return &rateLimiter{rps: rps, burst: rps * 2, buckets: make(map[string]*tokenBucket)}
}

func (rl *rateLimiter) allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	now := time.Now()
	b, ok := rl.buckets[key]
	if !ok {
		rl.buckets[key] = &tokenBucket{tokens: rl.burst - 1, last: now}
		return true
	}
	elapsed := now.Sub(b.last).Seconds()
	b.last = now
	b.tokens += elapsed * rl.rps
	if b.tokens > rl.burst {
		b.tokens = rl.burst
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

type Server struct {
	cfg        config.Config
	slowBrain  *ai.SlowBrain
	httpClient *http.Client
	upgrader   websocket.Upgrader
	ipLimiter  *rateLimiter
	accLimiter *rateLimiter

	mu         sync.Mutex
	rooms      map[string]*game.Room
	conns      map[string]map[*wsPeer]bool // roomID -> peer set
	ipConns    map[string]int
	quickSaves map[string][]byte

	handler http.Handler
}

func NewServer(cfg config.Config) *Server {
	s := &Server{
		cfg:        cfg,
		slowBrain:  ai.NewSlowBrain(cfg.FreeLLMConfigPath),
		httpClient: &http.Client{Timeout: 4 * time.Second},
		ipLimiter:  newRateLimiter(cfg.RateLimitIPRPS),
		accLimiter: newRateLimiter(cfg.RateLimitAcctRPS),
		rooms:      make(map[string]*game.Room),
		conns:      make(map[string]map[*wsPeer]bool),
		ipConns:    make(map[string]int),
		quickSaves: make(map[string][]byte),
	}
	s.upgrader = websocket.Upgrader{
		ReadBufferSize:  8192,
		WriteBufferSize: 16384,
		CheckOrigin:     func(_ *http.Request) bool { return true },
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/ws/battle", s.handleWSBattle)
	mux.HandleFunc("/api/v1/battle/rooms", s.handleListRooms)
	mux.HandleFunc("/api/v1/battle/rooms/", s.handleRoomSubroutes)

	s.handler = withCORS(cfg.CORSAllowedOrigins, s.rateLimitIP(mux))
	return s
}

func (s *Server) rateLimitIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && !s.ipLimiter.allow(clientIP(r)) {
			auditLog("battle.rate_limited_ip", "", clientIP(r), r.URL.Path)
			writeErr(w, http.StatusTooManyRequests, "rate_limited_ip", "too many requests from IP")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func auditLog(event, actor, ip, detail string) {
	b, _ := json.Marshal(map[string]any{
		"ts":     time.Now().UTC().Format(time.RFC3339),
		"event":  event,
		"actor":  actor,
		"ip":     ip,
		"detail": detail,
	})
	log.Println(string(b))
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	activeRooms := len(s.rooms)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"service":      "homm3-server-battle",
		"active_rooms": activeRooms,
	})
}

func (s *Server) handleListRooms(w http.ResponseWriter, _ *http.Request) {
	type roomSummary struct {
		RoomID       string `json:"room_id"`
		Mode         string `json:"mode"`
		TemplateCode string `json:"template_code,omitempty"`
		Round        int    `json:"round"`
		Phase        string `json:"phase"`
		PlayerCount  int    `json:"player_count"`
	}
	s.mu.Lock()
	list := make([]roomSummary, 0, len(s.rooms))
	for _, rm := range s.rooms {
		sn := rm.Snapshot()
		list = append(list, roomSummary{
			RoomID: sn.RoomID, Mode: sn.Mode, TemplateCode: sn.TemplateCode, Round: sn.Round, Phase: sn.Phase, PlayerCount: sn.PlayerCount,
		})
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"rooms": list,
	})
}

func (s *Server) handleRoomSubroutes(w http.ResponseWriter, r *http.Request) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/v1/battle/rooms/")
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 {
		writeErr(w, http.StatusNotFound, "not_found", "unknown battle room route")
		return
	}
	roomID, sub := parts[0], parts[1]
	// Authenticate room subroutes with the room's signed battle ticket.
	tok := strings.TrimSpace(r.URL.Query().Get("ticket"))
	if tok == "" {
		tok = strings.TrimPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	}
	claims, err := ticket.Verify(tok, s.cfg.InternalSecret, time.Now())
	if err != nil || claims.RoomID != roomID {
		auditLog("battle.room_route_unauthorized", "", clientIP(r), roomID+"/"+sub)
		writeErr(w, http.StatusUnauthorized, "unauthorized_room_action", "valid room battle ticket required")
		return
	}
	s.mu.Lock()
	rm := s.rooms[roomID]
	s.mu.Unlock()
	if rm == nil {
		writeErr(w, http.StatusNotFound, "room_not_found", "room not active")
		return
	}
	switch sub {
	case "quicksave":
		raw, err := rm.ExportQuickSave()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "quicksave_failed", err.Error())
			return
		}
		s.mu.Lock()
		s.quickSaves[roomID] = raw
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "room_id": roomID, "bytes": len(raw)})
	case "resume":
		s.mu.Lock()
		raw := s.quickSaves[roomID]
		s.mu.Unlock()
		if len(raw) == 0 {
			writeErr(w, http.StatusNotFound, "no_quicksave", "no quicksave snapshot for room")
			return
		}
		if err := rm.ImportQuickSave(raw); err != nil {
			writeErr(w, http.StatusInternalServerError, "resume_failed", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "snapshot": rm.Snapshot()})
	case "ai-directive":
		dir := rm.RefreshMacroDirective(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "directive": dir})
	default:
		writeErr(w, http.StatusNotFound, "not_found", "unsupported subroute")
	}
}

func (s *Server) handleWSBattle(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSpace(r.URL.Query().Get("ticket"))
	if tok == "" {
		tok = strings.TrimPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	}
	claims, err := ticket.Verify(tok, s.cfg.InternalSecret, time.Now())
	if err != nil {
		auditLog("battle.ws_auth_failed", "", clientIP(r), err.Error())
		writeErr(w, http.StatusUnauthorized, "invalid_ticket", err.Error())
		return
	}

	ip := clientIP(r)
	s.mu.Lock()
	if s.ipConns[ip] >= s.cfg.MaxConnsPerIP {
		s.mu.Unlock()
		auditLog("battle.ws_ip_limit", claims.PlayerID, ip, claims.RoomID)
		writeErr(w, http.StatusTooManyRequests, "ws_ip_conn_limit", "max concurrent WebSocket connections per IP reached")
		return
	}
	s.ipConns[ip]++
	s.mu.Unlock()

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.mu.Lock()
		s.ipConns[ip]--
		s.mu.Unlock()
		return
	}
	conn.SetReadLimit(s.cfg.MaxMessageBytes)
	_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	conn.SetPongHandler(func(string) error {
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})
	auditLog("battle.ws_connected", claims.PlayerID, ip, fmt.Sprintf("room=%s mode=%s tpl=%s", claims.RoomID, claims.Mode, claims.TemplateCode))

	rm := s.getOrCreateRoom(claims)
	snap, reconnected := rm.AddOrReconnectPlayer(claims.PlayerID, claims.DisplayName, claims.TrialCosmeticID)

	peer := &wsPeer{conn: conn, playerID: claims.PlayerID}
	s.mu.Lock()
	if s.conns[claims.RoomID] == nil {
		s.conns[claims.RoomID] = make(map[*wsPeer]bool)
	}
	s.conns[claims.RoomID][peer] = true
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.conns[claims.RoomID], peer)
		s.ipConns[ip]--
		if s.ipConns[ip] <= 0 {
			delete(s.ipConns, ip)
		}
		s.mu.Unlock()
		_ = conn.Close()
	}()

	// Send initial welcome + snapshot (flat JSON compatible with Unity JsonUtility).
	_ = peer.writeJSON(map[string]any{
		"type":        "welcome",
		"reconnected": reconnected,
		"player_id":   claims.PlayerID,
		"snapshot":    snap,
	})
	// Broadcast newly joined teammate/opponent immediately to all other peers in the room.
	if !reconnected {
		s.broadcastExcept(claims.RoomID, peer, map[string]any{
			"type":     "state_update",
			"snapshot": snap,
		})
	}

	// Trigger non-blocking slow-brain refresh on room start.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		dir := rm.RefreshMacroDirective(ctx)
		s.broadcast(claims.RoomID, map[string]any{
			"type":      "macro_directive",
			"directive": dir,
		})
	}()

	doneCh := make(chan struct{})
	defer close(doneCh)
	// Keepalive ping + simultaneous-turn deadline auto-advance loop
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-doneCh:
				return
			case now := <-ticker.C:
				peer.writeMu.Lock()
				_ = conn.WriteControl(websocket.PingMessage, []byte("ping"), now.Add(5*time.Second))
				peer.writeMu.Unlock()
				if autoSnap, justSettled, advanced := rm.CheckTurnDeadline(now); advanced {
					s.broadcast(claims.RoomID, map[string]any{"type": "state_sync", "snapshot": autoSnap})
					if justSettled {
						go s.postSettlementCallback(rm, autoSnap)
					}
				}
			}
		}
	}()

	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			break
		}
		_ = conn.SetReadDeadline(time.Now().Add(90 * time.Second))
		if !s.accLimiter.allow(claims.PlayerID) {
			auditLog("battle.rate_limited_account", claims.PlayerID, ip, claims.RoomID)
			_ = peer.writeJSON(map[string]any{"type": "error", "message": "action rate limited; slow down"})
			continue
		}
		var act game.ClientAction
		if err := json.Unmarshal(payload, &act); err != nil {
			_ = peer.writeJSON(map[string]any{"type": "error", "message": "invalid action json"})
			continue
		}
		updated, justSettled, err := rm.HandleAction(claims.PlayerID, act, time.Now())
		if err != nil {
			_ = peer.writeJSON(map[string]any{"type": "error", "message": err.Error()})
			continue
		}
		s.broadcast(claims.RoomID, map[string]any{
			"type":     "state_sync",
			"snapshot": updated,
		})
		if justSettled {
			go s.postSettlementCallback(rm, updated)
		}
	}
}

func (s *Server) getOrCreateRoom(claims ticket.BattleTicket) *game.Room {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rm, ok := s.rooms[claims.RoomID]; ok {
		return rm
	}
	rm := game.NewRoomWithOptions(claims.RoomID, claims.Mode, claims.TemplateCode, claims.Template, claims.HostDLCIDs, s.slowBrain, s.cfg.AllowDebugActions)
	s.rooms[claims.RoomID] = rm
	return rm
}

func (s *Server) broadcast(roomID string, msg any) {
	s.broadcastExcept(roomID, nil, msg)
}

func (s *Server) broadcastExcept(roomID string, exclude *wsPeer, msg any) {
	raw, err := json.Marshal(msg)
	if err != nil {
		return
	}
	s.mu.Lock()
	peers := make([]*wsPeer, 0, len(s.conns[roomID]))
	for p := range s.conns[roomID] {
		if p != exclude {
			peers = append(peers, p)
		}
	}
	s.mu.Unlock()
	for _, p := range peers {
		_ = p.writeRaw(raw)
	}
}

func (s *Server) postSettlementCallback(rm *game.Room, snap game.RoomSnapshot) {
	if strings.TrimSpace(s.cfg.PlatformCallbackURL) == "" {
		return
	}
	type playerRes struct {
		PlayerID      string `json:"player_id"`
		Won           bool   `json:"won"`
		TravelogueXP  int64  `json:"travelogue_xp"`
		FeverTriggers int    `json:"fever_triggers"`
	}
	players := rm.PlayerIDs()
	xpCap := rm.RewardCapMult()
	results := make([]playerRes, 0, len(players))
	for _, pid := range players {
		won := rm.PlayerTeam(pid) == snap.WinnerTeam
		baseXP := 150.0
		if !won {
			baseXP = 90.0
		}
		results = append(results, playerRes{
			PlayerID:      pid,
			Won:           won,
			TravelogueXP:  int64(math.Round(baseXP * xpCap)),
			FeverTriggers: snap.FeverTriggers,
		})
	}
	nonce := fmt.Sprintf("n_%d", time.Now().UnixNano())
	body := map[string]any{
		"match_id":     snap.MatchID,
		"room_id":      snap.RoomID,
		"mode":         snap.Mode,
		"duration_sec": rm.DurationSec(),
		"nonce":        nonce,
		"results":      results,
	}
	raw, _ := json.Marshal(body)
	endpoint := strings.TrimRight(s.cfg.PlatformCallbackURL, "/") + "/api/v1/internal/battle/settlement"
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Signature", ticket.SignSettlement(snap.MatchID, snap.RoomID, nonce, s.cfg.InternalSecret))
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
}

func withCORS(allowedOrigins string, next http.Handler) http.Handler {
	if strings.TrimSpace(allowedOrigins) == "" {
		allowedOrigins = "*"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", allowedOrigins)
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	if rip := strings.TrimSpace(r.Header.Get("X-Real-IP")); rip != "" {
		return rip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, errCode, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error_code": errCode, "message": msg})
}
