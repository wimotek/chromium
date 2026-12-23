package edgeagent

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// TicketPrefix marks HMAC-SHA256 stateless session tickets issued to approved edge nodes.
	TicketPrefix = "wmtk_st_"
	// DefaultTicketTTLSeconds is 30 days.
	DefaultTicketTTLSeconds = 30 * 24 * 3600
)

var (
	ErrInvalidTicketFormat = errors.New("invalid session ticket format")
	ErrInvalidTicketSig    = errors.New("invalid session ticket signature")
	ErrExpiredTicket       = errors.New("session ticket expired")
)

// SessionClaims represents the verified payload inside a stateless edge node ticket.
type SessionClaims struct {
	NodeUUID string `json:"u"`
	OwnerID  int64  `json:"o,omitempty"` // 0 for single-user Hub, user_id for SaaS multi-tenant Hub
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

// SessionTicketManager issues and validates stateless HMAC-SHA256 session tickets.
type SessionTicketManager struct {
	secretKey []byte
}

// NewSessionTicketManager constructs a ticket manager with the Hub signing secret.
func NewSessionTicketManager(secret string) *SessionTicketManager {
	return &SessionTicketManager{secretKey: []byte(secret)}
}

// Issue creates a signed stateless ticket for a node UUID (optional ownerID for multi-tenant SaaS).
func (m *SessionTicketManager) Issue(nodeUUID string, ttlSeconds int64, ownerID ...int64) (string, error) {
	if strings.TrimSpace(nodeUUID) == "" {
		return "", errors.New("nodeUUID is required")
	}
	if ttlSeconds <= 0 {
		ttlSeconds = DefaultTicketTTLSeconds
	}
	now := time.Now().Unix()
	var oid int64
	if len(ownerID) > 0 {
		oid = ownerID[0]
	}
	claims := SessionClaims{
		NodeUUID: nodeUUID,
		OwnerID:  oid,
		IssuedAt: now,
		Expires:  now + ttlSeconds,
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(raw)
	sig := m.sign(payloadB64)
	return fmt.Sprintf("%s%s.%s", TicketPrefix, payloadB64, sig), nil
}

// Verify validates the HMAC signature and expiration timestamp of a session ticket.
func (m *SessionTicketManager) Verify(ticket string) (*SessionClaims, error) {
	trimmed := strings.TrimSpace(ticket)
	if !strings.HasPrefix(trimmed, TicketPrefix) {
		return nil, ErrInvalidTicketFormat
	}
	body := strings.TrimPrefix(trimmed, TicketPrefix)
	parts := strings.Split(body, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, ErrInvalidTicketFormat
	}
	expectedSig := m.sign(parts[0])
	if !hmac.Equal([]byte(expectedSig), []byte(parts[1])) {
		return nil, ErrInvalidTicketSig
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrInvalidTicketFormat
	}
	var claims SessionClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, ErrInvalidTicketFormat
	}
	if claims.NodeUUID == "" {
		return nil, ErrInvalidTicketFormat
	}
	if claims.Expires > 0 && time.Now().Unix() >= claims.Expires {
		return nil, ErrExpiredTicket
	}
	return &claims, nil
}

// VerifyForNode verifies a ticket and asserts it belongs to the expected nodeUUID.
func (m *SessionTicketManager) VerifyForNode(ticket, expectedNodeUUID string) (*SessionClaims, error) {
	claims, err := m.Verify(ticket)
	if err != nil {
		return nil, err
	}
	if expectedNodeUUID != "" && subtle.ConstantTimeCompare([]byte(claims.NodeUUID), []byte(expectedNodeUUID)) != 1 {
		return nil, ErrInvalidTicketSig
	}
	return claims, nil
}

func (m *SessionTicketManager) sign(payload string) string {
	mac := hmac.New(sha256.New, m.secretKey)
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyJoinToken performs a constant-time comparison against the expected join token.
func VerifyJoinToken(provided, expected string) bool {
	p := strings.TrimSpace(provided)
	e := strings.TrimSpace(expected)
	if p == "" || e == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(p), []byte(e)) == 1
}

// GeneratePrefixedToken generates a cryptographically secure random hex token with prefix.
func GeneratePrefixedToken(prefix string, byteLen int) string {
	if byteLen <= 0 {
		byteLen = 24
	}
	buf := make([]byte, byteLen)
	_, _ = rand.Read(buf)
	return prefix + hex.EncodeToString(buf)
}
