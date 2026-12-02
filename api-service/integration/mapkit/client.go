// Package mapkit signs short-lived ES256 JWT client tokens for Apple MapKit JS
// with 15-minute TTL and 60-second expiry-skew memoization
// (matching web/lib/places/mapkit.ts & web/app/api/mapkit-token/route.ts 1:1).
package mapkit

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"coffeemode-api/common/logger"
	"coffeemode-api/util"
)

const (
	tokenTTLSeconds        = 15 * 60
	memoRefreshSkewSeconds = 60
	p256CoordSize          = 32
)

var (
	// ErrNotConfigured is returned when MapKit credentials or origin are missing/malformed.
	ErrNotConfigured = errors.New("mapkit credentials are not configured")
	// ErrTokenSign is returned when parsing the private key or signing the ES256 JWT fails.
	ErrTokenSign = errors.New("failed to sign mapkit token")
)

// Config holds Apple MapKit JS signing credentials.
type Config struct {
	TeamID     string
	KeyID      string
	PrivateKey string
	Origin     string
}

// Client mints and memoizes Apple MapKit JS ES256 JWTs.
type Client interface {
	GetToken(ctx context.Context) (string, error)
	IsConfigured() bool
}

type memoEntry struct {
	token       string
	exp         int64
	fingerprint string
}

type client struct {
	cfg   *Config
	nowFn func() time.Time
	mu    sync.Mutex
	memo  *memoEntry
}

var defaultClient Client

// Init initializes the package-level MapKit client singleton.
func Init(cfg Config) {
	defaultClient = NewClient(cfg, nil)
	if normalizeConfig(cfg) == nil {
		logger.CtxWarnf(context.Background(), "[integration.mapkit] Apple MapKit credentials not configured")
	} else {
		logger.CtxInfof(context.Background(), "[integration.mapkit] initialized")
	}
}

// GetClient returns the initialized MapKit Client singleton.
func GetClient() Client {
	return defaultClient
}

// SetClient replaces the package-level Client (intended for unit tests).
func SetClient(c Client) {
	defaultClient = c
}

// NewClient constructs a MapKit token signer with optional custom clock (for tests).
func NewClient(cfg Config, nowFn func() time.Time) Client {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &client{
		cfg:   normalizeConfig(cfg),
		nowFn: nowFn,
	}
}

// IsConfigured reports whether valid MapKit signing credentials and origin are present.
func (c *client) IsConfigured() bool {
	return c != nil && c.cfg != nil
}

// GetToken returns a memoized or freshly signed 15-minute ES256 MapKit JS JWT.
func (c *client) GetToken(_ context.Context) (string, error) {
	if c.cfg == nil {
		return "", ErrNotConfigured
	}

	fingerprint := strings.Join([]string{c.cfg.TeamID, c.cfg.KeyID, c.cfg.PrivateKey, c.cfg.Origin}, "\x00")
	nowSec := c.nowFn().Unix()

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.memo != nil && c.memo.fingerprint == fingerprint && c.memo.exp-nowSec >= memoRefreshSkewSeconds {
		return c.memo.token, nil
	}

	token, exp, err := generateToken(c.cfg, nowSec)
	if err != nil {
		return "", err
	}
	c.memo = &memoEntry{
		token:       token,
		exp:         exp,
		fingerprint: fingerprint,
	}
	return token, nil
}

func normalizeConfig(cfg Config) *Config {
	teamID := strings.TrimSpace(cfg.TeamID)
	keyID := strings.TrimSpace(cfg.KeyID)
	privateKey := strings.TrimSpace(cfg.PrivateKey)
	rawOrigin := strings.TrimSpace(cfg.Origin)
	if teamID == "" || keyID == "" || privateKey == "" || rawOrigin == "" {
		return nil
	}
	u, err := url.Parse(rawOrigin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil
	}
	return &Config{
		TeamID:     teamID,
		KeyID:      keyID,
		PrivateKey: privateKey,
		Origin:     u.Scheme + "://" + u.Host,
	}
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type jwtPayload struct {
	Iss    string `json:"iss"`
	Iat    int64  `json:"iat"`
	Exp    int64  `json:"exp"`
	Scope  string `json:"scope"`
	Origin string `json:"origin"`
}

func generateToken(cfg *Config, issuedAt int64) (string, int64, error) {
	privKey, err := parseECPrivateKey(cfg.PrivateKey)
	if err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrTokenSign, err)
	}

	exp := issuedAt + tokenTTLSeconds
	headerBytes, err := util.MarshalToBytes(jwtHeader{
		Alg: "ES256",
		Kid: cfg.KeyID,
		Typ: "JWT",
	})
	if err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrTokenSign, err)
	}
	payloadBytes, err := util.MarshalToBytes(jwtPayload{
		Iss:    cfg.TeamID,
		Iat:    issuedAt,
		Exp:    exp,
		Scope:  "mapkit_js",
		Origin: cfg.Origin,
	})
	if err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrTokenSign, err)
	}

	unsigned := base64.RawURLEncoding.EncodeToString(headerBytes) + "." +
		base64.RawURLEncoding.EncodeToString(payloadBytes)

	digest := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, privKey, digest[:])
	if err != nil {
		return "", 0, fmt.Errorf("%w: %v", ErrTokenSign, err)
	}

	sig := make([]byte, p256CoordSize*2)
	r.FillBytes(sig[:p256CoordSize])
	s.FillBytes(sig[p256CoordSize:])

	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig), exp, nil
}

func parseECPrivateKey(rawPEM string) (*ecdsa.PrivateKey, error) {
	normalized := strings.ReplaceAll(rawPEM, `\n`, "\n")
	block, _ := pem.Decode([]byte(normalized))
	if block == nil {
		return nil, ErrTokenSign
	}
	if key, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		ecKey, ok := key.(*ecdsa.PrivateKey)
		if !ok || ecKey.Curve != elliptic.P256() {
			return nil, ErrTokenSign
		}
		return ecKey, nil
	}
	ecKey, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil || ecKey.Curve != elliptic.P256() {
		return nil, ErrTokenSign
	}
	return ecKey, nil
}
