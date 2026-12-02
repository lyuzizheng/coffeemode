//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"

	"coffeemode-api/dto"
	"coffeemode-api/util"
)

const (
	// ServiceAccountID is the seeded CafeMood community-handoff profile UUID (migration 0016/0024).
	ServiceAccountID = "00000000-0000-4000-a000-000000000001"
	// DefaultTestDatabaseURL is the local Docker PostGIS connection string.
	DefaultTestDatabaseURL = "postgres://coffeemode:coffeemode@127.0.0.1:5432/coffeemode?sslmode=disable"
	// DefaultStubToken is the shared auth token configured on in-memory upstream stubs.
	DefaultStubToken = "itest-stub-token"
	// DefaultTurnstileSecret is the Turnstile secret configured on the test server.
	DefaultTurnstileSecret = "itest-turnstile-secret"
)

// HarnessOptions customizes a Harness instance (e.g. BETA_MODE, rate-limit config).
type HarnessOptions struct {
	BetaMode             string
	CacheEnabled         *bool
	TurnstileSecret      string
	RateLimitsConfigPath string
	AppConfigPath        string
}

// SeededUser holds an inserted auth_user + auth_session + profiles row set.
type SeededUser struct {
	UserID       string
	Email        string
	DisplayName  string
	SessionToken string
	CookieHeader string
}

// Harness boots the real compiled api-service binary against real PostGIS and
// in-memory upstream stubs (poi-service, image-service, Turnstile).
type Harness struct {
	BaseURL       string
	PostgresDSN   string
	DB            *sql.DB
	ServerCmd     *exec.Cmd
	ServerPort    int
	POIStub       *POIStub
	ImageStub     *ImageStub
	TurnstileStub *TurnstileStub
	HTTPClient    *http.Client
	serverLogFile *os.File
}

var (
	buildOnce     sync.Once
	cachedBinPath string
	buildBinErr   error
)

// NewHarness starts in-memory stubs, connects to PostGIS, builds (once per test
// process) and spawns the compiled api-service binary on an ephemeral port, and
// waits until GET /ping returns 200.
func NewHarness(opts ...HarnessOptions) (*Harness, error) {
	var opt HarnessOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	betaMode := opt.BetaMode
	if betaMode == "" {
		betaMode = "false"
	}
	cacheEnabled := true
	if opt.CacheEnabled != nil {
		cacheEnabled = *opt.CacheEnabled
	}
	turnstileSecret := opt.TurnstileSecret
	if turnstileSecret == "" {
		turnstileSecret = DefaultTurnstileSecret
	}

	poiStub := NewPOIStub(DefaultStubToken)
	imageStub := NewImageStub(DefaultStubToken)
	turnstileStub := NewTurnstileStub()

	pgDSN := envOr("TEST_DATABASE_URL", DefaultTestDatabaseURL)

	h := &Harness{
		PostgresDSN:   pgDSN,
		POIStub:       poiStub,
		ImageStub:     imageStub,
		TurnstileStub: turnstileStub,
		HTTPClient:    &http.Client{Timeout: 10 * time.Second},
	}

	if err := h.initDB(); err != nil {
		h.Close()
		return nil, fmt.Errorf("initDB: %w", err)
	}

	port, err := freePort()
	if err != nil {
		h.Close()
		return nil, fmt.Errorf("freePort: %w", err)
	}
	h.ServerPort = port
	h.BaseURL = fmt.Sprintf("http://127.0.0.1:%d", port)

	binPath, err := ensureServerBinary()
	if err != nil {
		h.Close()
		return nil, fmt.Errorf("ensureServerBinary: %w", err)
	}
	if err := h.startServer(binPath, betaMode, cacheEnabled, turnstileSecret, opt); err != nil {
		h.Close()
		return nil, fmt.Errorf("startServer: %w", err)
	}
	if err := h.waitForServer(30 * time.Second); err != nil {
		h.dumpServerLogs()
		h.Close()
		return nil, fmt.Errorf("waitForServer: %w", err)
	}
	return h, nil
}

// Close tears down the server process, DB pool, log file, and in-memory stubs.
func (h *Harness) Close() {
	if h.ServerCmd != nil && h.ServerCmd.Process != nil {
		_ = h.ServerCmd.Process.Kill()
		_, _ = h.ServerCmd.Process.Wait()
	}
	if h.serverLogFile != nil {
		_ = h.serverLogFile.Close()
		_ = os.Remove(h.serverLogFile.Name())
	}
	if h.DB != nil {
		_ = h.DB.Close()
	}
	if h.POIStub != nil {
		h.POIStub.Close()
	}
	if h.ImageStub != nil {
		h.ImageStub.Close()
	}
	if h.TurnstileStub != nil {
		h.TurnstileStub.Close()
	}
}

// MustTruncateAll truncates all transactional tables in FK-safe order while
// preserving the seeded CafeMood service account profile row.
func (h *Harness) MustTruncateAll(ctx context.Context) error {
	tables := []string{
		"checkin_likes",
		"checkins",
		"navigations",
		"cafes",
		"image_upload_intents",
		"helpful_ranking_entries",
		"helpful_ranking_runs",
		"profile_city_backfill_audit",
		"beta_allowlist",
		"runtime_config",
		"auth_session",
		"auth_account",
		"auth_verification",
		"auth_user",
	}
	stmt := fmt.Sprintf("TRUNCATE %s RESTART IDENTITY CASCADE", strings.Join(tables, ", "))
	if _, err := h.DB.ExecContext(ctx, stmt); err != nil {
		return fmt.Errorf("truncate transactional tables: %w", err)
	}
	if _, err := h.DB.ExecContext(ctx, "DELETE FROM profiles WHERE id <> $1", ServiceAccountID); err != nil {
		return fmt.Errorf("delete non-service profiles: %w", err)
	}
	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO profiles (id, display_name) VALUES ($1, 'CafeMood') ON CONFLICT (id) DO NOTHING`,
		ServiceAccountID,
	); err != nil {
		return fmt.Errorf("ensure service account profile: %w", err)
	}
	return nil
}

// SeedUserSession inserts real auth_user, auth_session, profiles, and optional
// beta_allowlist rows and returns a ready-to-use SeededUser.
func (h *Harness) SeedUserSession(ctx context.Context, email, displayName string, allowBeta bool) (*SeededUser, error) {
	return h.seedUserWithExpiry(ctx, email, displayName, allowBeta, time.Now().UTC().Add(24*time.Hour))
}

// SeedExpiredSession inserts a user whose auth_session is already expired.
func (h *Harness) SeedExpiredSession(ctx context.Context, email, displayName string) (*SeededUser, error) {
	return h.seedUserWithExpiry(ctx, email, displayName, true, time.Now().UTC().Add(-1*time.Hour))
}

func (h *Harness) seedUserWithExpiry(
	ctx context.Context,
	email, displayName string,
	allowBeta bool,
	expiresAt time.Time,
) (*SeededUser, error) {
	userID := uuid.NewString()
	normEmail := strings.ToLower(strings.TrimSpace(email))
	if displayName == "" {
		displayName = "Test User"
	}
	sessionToken := "tok_" + strings.ReplaceAll(uuid.NewString(), "-", "")

	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO auth_user (id, name, email, email_verified) VALUES ($1, $2, $3, true)`,
		userID, displayName, normEmail,
	); err != nil {
		return nil, fmt.Errorf("insert auth_user: %w", err)
	}
	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO auth_session (expires_at, token, user_id) VALUES ($1, $2, $3)`,
		expiresAt, sessionToken, userID,
	); err != nil {
		return nil, fmt.Errorf("insert auth_session: %w", err)
	}
	if _, err := h.DB.ExecContext(
		ctx,
		`INSERT INTO profiles (id, display_name) VALUES ($1, $2)`,
		userID, displayName,
	); err != nil {
		return nil, fmt.Errorf("insert profiles: %w", err)
	}
	if allowBeta {
		if _, err := h.DB.ExecContext(
			ctx,
			`INSERT INTO beta_allowlist (email) VALUES ($1) ON CONFLICT (email) DO NOTHING`,
			normEmail,
		); err != nil {
			return nil, fmt.Errorf("insert beta_allowlist: %w", err)
		}
	}

	return &SeededUser{
		UserID:       userID,
		Email:        normEmail,
		DisplayName:  displayName,
		SessionToken: sessionToken,
		CookieHeader: "cm_auth.session_token=" + sessionToken,
	}, nil
}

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

// --- internal helpers ---

func (h *Harness) initDB() error {
	var lastErr error
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		db, err := sql.Open("pgx", h.PostgresDSN)
		if err != nil {
			lastErr = err
			time.Sleep(300 * time.Millisecond)
			continue
		}
		if err := db.Ping(); err != nil {
			_ = db.Close()
			lastErr = err
			time.Sleep(300 * time.Millisecond)
			continue
		}
		h.DB = db
		return nil
	}
	return fmt.Errorf("postgres not ready after retries: %w", lastErr)
}

func (h *Harness) startServer(
	binPath, betaMode string,
	cacheEnabled bool,
	turnstileSecret string,
	opt HarnessOptions,
) error {
	logFile, err := os.CreateTemp("", "coffeemode-itest-server-*.log")
	if err != nil {
		return fmt.Errorf("create server log file: %w", err)
	}
	h.serverLogFile = logFile

	apiServiceDir := findAPIServiceDir()
	repoRoot := filepath.Dir(apiServiceDir)

	appConfigPath := opt.AppConfigPath
	if appConfigPath == "" {
		appConfigPath = filepath.Join(repoRoot, "web", "config", "app.yaml")
	}
	rateLimitsPath := opt.RateLimitsConfigPath
	if rateLimitsPath == "" {
		rateLimitsPath = filepath.Join(repoRoot, "web", "config", "rate-limits.yaml")
	}

	cacheStr := "false"
	if cacheEnabled {
		cacheStr = "true"
	}

	cmd := exec.Command(binPath)
	cmd.Dir = apiServiceDir
	cmd.Env = append(os.Environ(),
		"ENVIRONMENT=testing",
		"APP_ENV=testing",
		"SERVER_PORT="+fmt.Sprintf(":%d", h.ServerPort),
		"SITE_URL="+h.BaseURL,
		"DATABASE_URL="+h.PostgresDSN,
		"RUN_MIGRATIONS_ON_BOOT=false",
		"POI_SERVICE_URL="+h.POIStub.URL(),
		"POI_SERVICE_TOKEN="+DefaultStubToken,
		"IMAGE_SERVICE_URL="+h.ImageStub.URL(),
		"IMAGE_SERVICE_TOKEN="+DefaultStubToken,
		"TURNSTILE_SECRET_KEY="+turnstileSecret,
		"TURNSTILE_SITEVERIFY_URL="+h.TurnstileStub.URL(),
		"APP_CONFIG_PATH="+appConfigPath,
		"RATE_LIMITS_CONFIG_PATH="+rateLimitsPath,
		"BETA_MODE="+betaMode,
		"CACHE_ENABLED="+cacheStr,
		"CACHE_BACKEND=memory",
		"SERVICE_ACCOUNT_ID="+ServiceAccountID,
	)
	cmd.Stdout = logFile
	cmd.Stderr = logFile

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cmd.Start: %w", err)
	}
	h.ServerCmd = cmd
	return nil
}

func (h *Harness) waitForServer(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	pingURL := h.BaseURL + "/ping"
	for time.Now().Before(deadline) {
		if h.ServerCmd.ProcessState != nil && h.ServerCmd.ProcessState.Exited() {
			return fmt.Errorf("server process exited prematurely")
		}
		resp, err := client.Get(pingURL)
		if err == nil {
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("server not ready at %s after %s", pingURL, timeout)
}

func (h *Harness) dumpServerLogs() {
	if h.serverLogFile == nil {
		return
	}
	_ = h.serverLogFile.Sync()
	data, err := os.ReadFile(h.serverLogFile.Name())
	if err != nil {
		return
	}
	lines := strings.Split(string(data), "\n")
	start := 0
	if len(lines) > 200 {
		start = len(lines) - 200
	}
	fmt.Fprintf(os.Stderr, "--- server logs (%s) ---\n%s\n--- end server logs ---\n",
		h.serverLogFile.Name(), strings.Join(lines[start:], "\n"))
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func ensureServerBinary() (string, error) {
	if p := os.Getenv("ITEST_SERVER_BIN"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	buildOnce.Do(func() {
		apiDir := findAPIServiceDir()
		if apiDir == "" {
			buildBinErr = fmt.Errorf("cannot locate api-service/go.mod")
			return
		}
		tmpBin := filepath.Join(os.TempDir(), fmt.Sprintf("coffeemode_itest_%d", time.Now().UnixNano()))
		cmd := exec.Command("go", "build", "-o", tmpBin, ".")
		cmd.Dir = apiDir
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			buildBinErr = fmt.Errorf("go build api-service in %s: %w\n%s", apiDir, err, out.String())
			return
		}
		cachedBinPath = tmpBin
	})
	return cachedBinPath, buildBinErr
}

func findAPIServiceDir() string {
	dir, _ := os.Getwd()
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			if filepath.Base(dir) == "api-service" {
				return dir
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "api-service", "go.mod")); err == nil {
			return filepath.Join(dir, "api-service")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
