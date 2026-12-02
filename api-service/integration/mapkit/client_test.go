package mapkit_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/integration/mapkit"
)

func generateTestP256PEM(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return priv, string(pemBytes)
}

func TestClient_SignVerifyAndMemoize(t *testing.T) {
	t.Parallel()

	priv, pemStr := generateTestP256PEM(t)
	now := time.Unix(1_700_000_000, 0)
	clock := func() time.Time { return now }

	c := mapkit.NewClient(mapkit.Config{
		TeamID:     "TEAM123",
		KeyID:      "KEY456",
		PrivateKey: strings.ReplaceAll(pemStr, "\n", `\n`),
		Origin:     "https://coffeemode.app/some/path",
	}, clock)

	tok1, err := c.GetToken(context.Background())
	require.NoError(t, err)

	parts := strings.Split(tok1, ".")
	require.Len(t, parts, 3)

	headerRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	require.NoError(t, err)
	var header map[string]string
	require.NoError(t, json.Unmarshal(headerRaw, &header))
	assert.Equal(t, "ES256", header["alg"])
	assert.Equal(t, "KEY456", header["kid"])
	assert.Equal(t, "JWT", header["typ"])

	payloadRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(payloadRaw, &payload))
	assert.Equal(t, "TEAM123", payload["iss"])
	assert.Equal(t, "mapkit_js", payload["scope"])
	assert.Equal(t, "https://coffeemode.app", payload["origin"])
	assert.Equal(t, float64(1_700_000_000), payload["iat"])
	assert.Equal(t, float64(1_700_000_900), payload["exp"])

	// Verify IEEE P1363 ECDSA signature
	sigRaw, err := base64.RawURLEncoding.DecodeString(parts[2])
	require.NoError(t, err)
	require.Len(t, sigRaw, 64)
	r := new(big.Int).SetBytes(sigRaw[:32])
	s := new(big.Int).SetBytes(sigRaw[32:])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	assert.True(t, ecdsa.Verify(&priv.PublicKey, digest[:], r, s))

	// Within memo window (14m elapsed, 60s remaining) -> same token returned
	now = now.Add(14 * time.Minute)
	tok2, err := c.GetToken(context.Background())
	require.NoError(t, err)
	assert.Equal(t, tok1, tok2)

	// Inside 60s skew window (14m01s elapsed, 59s remaining) -> re-signed
	now = now.Add(time.Second)
	tok3, err := c.GetToken(context.Background())
	require.NoError(t, err)
	assert.NotEqual(t, tok1, tok3)
}

func TestClient_Errors(t *testing.T) {
	t.Parallel()

	t.Run("unconfigured", func(t *testing.T) {
		t.Parallel()
		c := mapkit.NewClient(mapkit.Config{}, nil)
		_, err := c.GetToken(context.Background())
		assert.ErrorIs(t, err, mapkit.ErrNotConfigured)
	})

	t.Run("invalid pem fails with ErrTokenSign", func(t *testing.T) {
		t.Parallel()
		c := mapkit.NewClient(mapkit.Config{
			TeamID:     "TEAM",
			KeyID:      "KEY",
			PrivateKey: "not-a-pem-key",
			Origin:     "https://coffeemode.app",
		}, nil)
		_, err := c.GetToken(context.Background())
		assert.ErrorIs(t, err, mapkit.ErrTokenSign)
	})
}
