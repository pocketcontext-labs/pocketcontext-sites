package sitesruntime

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

const (
	formChallengeDifficulty  = 12 // ~4,096 hashes avg (~60-150ms in browser crypto.subtle, 1 hash on server)
	formChallengeTTL         = 2 * time.Hour
	formChallengeMaxUsed     = 16384
	challengeSecretStoreKey  = "sites.forms.challenge_secret"
	challengeNonceCacheStore = "sites.forms.challenge_nonces"
)

type challengeNonceCache struct {
	mu   sync.Mutex
	used map[string]int64 // nonceID -> expMs
}

func getChallengeNonceCache(app core.App) *challengeNonceCache {
	if existing, ok := app.Store().Get(challengeNonceCacheStore).(*challengeNonceCache); ok && existing != nil {
		return existing
	}
	c := &challengeNonceCache{used: map[string]int64{}}
	app.Store().Set(challengeNonceCacheStore, c)
	return c
}

func (c *challengeNonceCache) consume(nonceID string, expMs, nowMs int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.used) >= formChallengeMaxUsed {
		for k, exp := range c.used {
			if exp <= nowMs {
				delete(c.used, k)
			}
		}
		if len(c.used) >= formChallengeMaxUsed {
			c.used = map[string]int64{}
		}
	}
	if _, exists := c.used[nonceID]; exists {
		return false
	}
	c.used[nonceID] = expMs
	return true
}

func getChallengeSecret(app core.App) ([]byte, error) {
	if cached, ok := app.Store().Get(challengeSecretStoreKey).([]byte); ok && len(cached) >= 32 {
		return cached, nil
	}
	rec, err := getSettingsRecord(app)
	if err != nil {
		return nil, err
	}
	hexSecret := strings.TrimSpace(rec.GetString("form_challenge_secret"))
	if hexSecret != "" {
		if raw, err := hex.DecodeString(hexSecret); err == nil && len(raw) >= 32 {
			app.Store().Set(challengeSecretStoreKey, raw)
			return raw, nil
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	rec.Set("form_challenge_secret", hex.EncodeToString(raw))
	if err := app.Save(rec); err != nil {
		return nil, err
	}
	app.Store().Set(challengeSecretStoreKey, raw)
	return raw, nil
}

func signChallengePayload(secret []byte, payload string) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func hasLeadingZeroBits(sum [32]byte, bits int) bool {
	if bits <= 0 {
		return true
	}
	if bits > 256 {
		return false
	}
	fullBytes := bits / 8
	remBits := bits % 8
	for i := 0; i < fullBytes; i++ {
		if sum[i] != 0 {
			return false
		}
	}
	if remBits > 0 {
		mask := byte(0xff << (8 - remBits))
		if sum[fullBytes]&mask != 0 {
			return false
		}
	}
	return true
}

func issueFormChallenge(app core.App, formRec *core.Record, now time.Time) (map[string]any, error) {
	secret, err := getChallengeSecret(app)
	if err != nil {
		return nil, err
	}
	saltBytes := make([]byte, 16)
	nonceBytes := make([]byte, 12)
	if _, err := rand.Read(saltBytes); err != nil {
		return nil, err
	}
	if _, err := rand.Read(nonceBytes); err != nil {
		return nil, err
	}
	slug := formRec.GetString("slug")
	salt := hex.EncodeToString(saltBytes)
	nonceID := hex.EncodeToString(nonceBytes)
	issuedMs := now.UTC().UnixMilli()
	expMs := issuedMs + formChallengeTTL.Milliseconds()
	minSubmitMs := formRec.GetInt("min_submit_ms")
	if minSubmitMs < 0 {
		minSubmitMs = 0
	}

	payload := fmt.Sprintf("v1|%s|%s|%d|%d|%d|%s", slug, salt, formChallengeDifficulty, issuedMs, expMs, nonceID)
	sig := signChallengePayload(secret, payload)
	token := base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(sig)

	return map[string]any{
		"token":         token,
		"salt":          salt,
		"difficulty":    formChallengeDifficulty,
		"min_submit_ms": minSubmitMs,
		"expires_at":    time.UnixMilli(expMs).UTC().Format(time.RFC3339),
	}, nil
}

// verifyFormChallenge validates the signed HMAC challenge token, single-use nonce,
// SHA-256 Proof-of-Work solution, and server-side minimum submission delay.
// Returns "" when valid, or a non-empty spam_reason string on failure.
func verifyFormChallenge(app core.App, expectedSlug, token, solution string, minSubmitMs int, now time.Time) string {
	token = strings.TrimSpace(token)
	solution = strings.TrimSpace(solution)
	if token == "" {
		return "challenge_missing"
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return "challenge_invalid"
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "challenge_invalid"
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "challenge_invalid"
	}
	secret, err := getChallengeSecret(app)
	if err != nil {
		return "challenge_invalid"
	}
	payload := string(payloadBytes)
	expectedSig := signChallengePayload(secret, payload)
	if !hmac.Equal(sigBytes, expectedSig) {
		return "challenge_invalid"
	}

	fields := strings.Split(payload, "|")
	if len(fields) != 7 || fields[0] != "v1" {
		return "challenge_invalid"
	}
	slug := fields[1]
	salt := fields[2]
	difficulty, err1 := strconv.Atoi(fields[3])
	issuedMs, err2 := strconv.ParseInt(fields[4], 10, 64)
	expMs, err3 := strconv.ParseInt(fields[5], 10, 64)
	nonceID := fields[6]
	if err1 != nil || err2 != nil || err3 != nil || slug != expectedSlug || salt == "" || nonceID == "" || difficulty < 1 || difficulty > 28 {
		return "challenge_invalid"
	}

	nowMs := now.UTC().UnixMilli()
	if nowMs > expMs {
		return "challenge_expired"
	}
	if solution == "" || len(solution) > 64 {
		return "challenge_pow"
	}
	sum := sha256.Sum256([]byte(salt + ":" + solution))
	if !hasLeadingZeroBits(sum, difficulty) {
		return "challenge_pow"
	}
	if !getChallengeNonceCache(app).consume(nonceID, expMs, nowMs) {
		return "challenge_replayed"
	}
	if minSubmitMs > 0 && nowMs-issuedMs < int64(minSubmitMs) {
		return "too_fast"
	}
	return ""
}

func handlePublicFormChallenge(re *core.RequestEvent, slug string, lim *ipLimiter) error {
	re.Response.Header().Set("Cache-Control", "no-store")
	if !formSlugPattern.MatchString(slug) || len(slug) > 48 {
		return re.NotFoundError("Form not found.", nil)
	}
	ip := extractClientIP(re.Request)
	if !lim.allow(ip) {
		return re.Error(http.StatusTooManyRequests, "Too many requests. Please try again shortly.", nil)
	}
	if origin := strings.TrimSpace(re.Request.Header.Get("Origin")); origin != "" {
		if u, err := url.Parse(origin); err != nil || !strings.EqualFold(u.Host, re.Request.Host) {
			return re.ForbiddenError("Cross-origin form challenges are not allowed.", nil)
		}
	}
	formRec, err := re.App.FindFirstRecordByData("site_forms", "slug", slug)
	if err != nil || !formRec.GetBool("enabled") {
		return re.NotFoundError("Form not found.", nil)
	}
	ch, err := issueFormChallenge(re.App, formRec, time.Now().UTC())
	if err != nil {
		return re.InternalServerError("Could not issue challenge.", err)
	}
	return re.JSON(http.StatusOK, ch)
}

// solveChallengeForTest finds a valid PoW solution for a given salt and difficulty.
// Intended for tests and tooling.
func solveChallenge(salt string, difficulty int) (string, error) {
	if salt == "" || difficulty < 1 || difficulty > 24 {
		return "", errors.New("invalid challenge parameters")
	}
	for i := uint64(0); i < 1<<24; i++ {
		cand := strconv.FormatUint(i, 10)
		sum := sha256.Sum256([]byte(salt + ":" + cand))
		if hasLeadingZeroBits(sum, difficulty) {
			return cand, nil
		}
	}
	return "", errors.New("could not solve challenge")
}
