//go:build integration

package integration

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"testing"

	"coffeemode-api/dto"
	"coffeemode-api/util"
)

// OriginHeader returns a same-origin header map matching the harness BaseURL.
func (h *Harness) OriginHeader() map[string]string {
	return map[string]string{"Origin": h.BaseURL}
}

// DoJSON sends an HTTP request with optional JSON body and headers, returning
// the response and fully read response body.
func (h *Harness) DoJSON(
	t *testing.T,
	method, path string,
	body any,
	headers map[string]string,
) (*http.Response, []byte) {
	t.Helper()

	var bodyReader io.Reader = http.NoBody
	if body != nil {
		raw, err := util.MarshalToBytes(body)
		if err != nil {
			t.Fatalf("DoJSON marshal body: %v", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(t.Context(), method, h.BaseURL+path, bodyReader)
	if err != nil {
		t.Fatalf("DoJSON NewRequest %s %s: %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := h.HTTPClient.Do(req)
	if err != nil {
		t.Fatalf("DoJSON %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("DoJSON read body %s %s: %v", method, path, err)
	}
	return resp, respBody
}

// DoWithCookie sends an HTTP request with Cookie, same-origin Origin header
// (for mutating methods unless overridden), and optional extra headers.
func (h *Harness) DoWithCookie(
	t *testing.T,
	method, path, cookie string,
	body any,
	extraHeaders map[string]string,
) (*http.Response, []byte) {
	t.Helper()

	headers := make(map[string]string, len(extraHeaders)+2)
	if method == http.MethodPost || method == http.MethodPut || method == http.MethodPatch || method == http.MethodDelete {
		headers["Origin"] = h.BaseURL
	}
	if cookie != "" {
		headers["Cookie"] = cookie
	}
	for k, v := range extraHeaders {
		headers[k] = v
	}
	return h.DoJSON(t, method, path, body, headers)
}

// DecodeJSON unmarshals data into target using sonic (coffeemode-api/util).
func DecodeJSON(t *testing.T, data []byte, target any) {
	t.Helper()
	if err := util.Unmarshal(data, target); err != nil {
		t.Fatalf("DecodeJSON failed: %v\nraw body: %s", err, string(data))
	}
}

// DecodeMap unmarshals a JSON object body into map[string]any.
func DecodeMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	DecodeJSON(t, data, &m)
	return m
}

// RequireStatus asserts that resp.StatusCode equals want, printing body on mismatch.
func RequireStatus(t *testing.T, resp *http.Response, body []byte, want int) {
	t.Helper()
	if resp.StatusCode != want {
		t.Fatalf("HTTP status: want %d, got %d\nbody=%s", want, resp.StatusCode, string(body))
	}
}

// RequireErrorEnvelope asserts a Spec 0011 canonical error envelope:
// exact HTTP status, non-empty X-Request-ID header matching body.request_id,
// non-empty body.message, and matching body.error code (when wantCode != "").
func RequireErrorEnvelope(t *testing.T, resp *http.Response, body []byte, wantStatus int, wantCode string) map[string]any {
	t.Helper()
	RequireStatus(t, resp, body, wantStatus)
	hdrReqID := resp.Header.Get("X-Request-ID")
	if hdrReqID == "" {
		t.Fatalf("expected non-empty X-Request-ID header on %d response; body=%s", wantStatus, string(body))
	}
	env := DecodeMap(t, body)
	errCode, _ := env["error"].(string)
	if errCode == "" {
		t.Fatalf("expected non-empty error field in envelope, got %v", env)
	}
	if wantCode != "" && errCode != wantCode {
		t.Fatalf("error code: want %q, got %q (envelope=%v)", wantCode, errCode, env)
	}
	if rawMsg, exists := env["message"]; exists {
		if _, ok := rawMsg.(string); !ok {
			t.Fatalf("expected string message field in envelope, got %T (%v)", rawMsg, env)
		}
	}
	bodyReqID, _ := env["request_id"].(string)
	if bodyReqID == "" || bodyReqID != hdrReqID {
		t.Fatalf("request_id mismatch: header=%q body=%q (envelope=%v)", hdrReqID, bodyReqID, env)
	}
	return env
}

// GenerateTestMapKitKey generates an ephemeral ECDSA P-256 keypair in PKCS8 PEM
// format for testing Apple MapKit JS ES256 JWT minting and signature verification.
func GenerateTestMapKitKey(t *testing.T) (string, *ecdsa.PublicKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("x509.MarshalPKCS8PrivateKey: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return string(pemBytes), &priv.PublicKey
}

// UploadTestPhoto presigns an upload via POST /api/images/upload (recording the
// image_upload_intents row in Postgres) and returns the minted imageUuid.
func (h *Harness) UploadTestPhoto(t *testing.T, cookie string) string {
	t.Helper()
	resp, raw := h.DoWithCookie(t, http.MethodPost, "/api/images/upload", cookie, map[string]any{"size": 1024}, nil)
	RequireStatus(t, resp, raw, http.StatusOK)
	var out dto.ImageUploadResponse
	DecodeJSON(t, raw, &out)
	if out.ImageUUID == "" {
		t.Fatal("UploadTestPhoto: empty imageUuid")
	}
	return out.ImageUUID
}
