package ticket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

type PVETemplateParams struct {
	Code          string  `json:"code"`
	Name          string  `json:"name"`
	Personality   string  `json:"personality"`
	HPMult        float64 `json:"hp_mult"`
	SpeedMult     float64 `json:"speed_mult"`
	SpawnRateMult float64 `json:"spawn_rate_mult"`
	FeintFreq     float64 `json:"feint_freq"`
	EnableLLM     bool    `json:"enable_llm"`
	EnableEaster  bool    `json:"enable_easter"`
	RewardCapMult float64 `json:"reward_cap_mult"`
}

type BattleTicket struct {
	RoomID          string             `json:"room_id"`
	PlayerID        string             `json:"player_id"`
	DisplayName     string             `json:"display_name"`
	Role            string             `json:"role"`
	Mode            string             `json:"mode"`
	TemplateCode    string             `json:"template_code,omitempty"`
	Template        *PVETemplateParams `json:"template,omitempty"`
	HostDLCIDs      []string           `json:"host_dlc_ids"`
	TrialCosmeticID string             `json:"trial_cosmetic_id,omitempty"`
	Nonce           string             `json:"nonce"`
	ExpiresUnix     int64              `json:"exp"`
}

func Verify(tok, secret string, now time.Time) (BattleTicket, error) {
	var zero BattleTicket
	parts := strings.Split(tok, ".")
	if len(parts) != 2 {
		return zero, errors.New("malformed battle ticket")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0]))
	expectedSig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expectedSig), []byte(parts[1])) {
		return zero, errors.New("invalid battle ticket signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return zero, err
	}
	var out BattleTicket
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, err
	}
	if out.RoomID == "" || out.PlayerID == "" {
		return zero, errors.New("incomplete ticket claims")
	}
	if now.Unix() > out.ExpiresUnix {
		return zero, errors.New("battle ticket expired")
	}
	return out, nil
}

func Sign(t BattleTicket, secret string) (string, error) {
	b, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(b)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(enc))
	return enc + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func SignSettlement(matchID, roomID, nonce, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(matchID + "|" + roomID + "|" + nonce))
	return hex.EncodeToString(mac.Sum(nil))
}
