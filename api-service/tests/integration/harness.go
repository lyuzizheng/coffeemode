//go:build integration

package integration

import (
	"bytes"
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
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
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

// HarnessOptions customizes a Harness instance (e.g. BETA_MODE, rate-limit config, MapKit credentials).
type HarnessOptions struct {
	BetaMode             string
	CacheEnabled         *bool
	TurnstileSecret      string
	RateLimitsConfigPath string
	AppConfigPath        string
	MapKitTeamID         string
	MapKitKeyID          string
	MapKitPrivateKey     string
	MapKitOrigin         string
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

// CleanupBinary removes the temporary compiled server binary built by ensureServerBinary.
func CleanupBinary() {
	if cachedBinPath != "" {
		_ = os.Remove(cachedBinPath)
		cachedBinPath = ""
	}
}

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

// Close gracefully stops the server process (SIGTERM with 5s timeout before Kill so
// -cover binaries flush GOCOVERDIR cleanly), then tears down DB, log file, and stubs.
func (h *Harness) Close() {
	if h.ServerCmd != nil && h.ServerCmd.Process != nil {
		done := make(chan struct{})
		go func() {
			_, _ = h.ServerCmd.Process.Wait()
			close(done)
		}()
		_ = h.ServerCmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = h.ServerCmd.Process.Kill()
			<-done
		}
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

	runMigrations := "false"
	var regclass sql.NullString
	if err := h.DB.QueryRow(`SELECT to_regclass('public.cafes')`).Scan(&regclass); err == nil && !regclass.Valid {
		runMigrations = "true"
	}

	cmd := exec.Command(binPath)
	cmd.Dir = apiServiceDir
	cmd.Env = append(os.Environ(),
		"ENVIRONMENT=testing",
		"APP_ENV=testing",
		"SERVER_PORT="+fmt.Sprintf(":%d", h.ServerPort),
		"SITE_URL="+h.BaseURL,
		"DATABASE_URL="+h.PostgresDSN,
		"RUN_MIGRATIONS_ON_BOOT="+runMigrations,
		"POI_SERVICE_URL="+h.POIStub.URL(),
		"POI_SERVICE_TOKEN="+DefaultStubToken,
		"IMAGE_SERVICE_URL="+h.ImageStub.URL(),
		"IMAGE_SERVICE_TOKEN="+DefaultStubToken,
		"TURNSTILE_SECRET_KEY="+turnstileSecret,
		"TURNSTILE_SITEVERIFY_URL="+h.TurnstileStub.URL(),
		"APPLE_MAPKIT_TEAM_ID="+opt.MapKitTeamID,
		"APPLE_MAPKIT_KEY_ID="+opt.MapKitKeyID,
		"APPLE_MAPKIT_PRIVATE_KEY="+opt.MapKitPrivateKey,
		"APPLE_MAPKIT_ORIGIN="+opt.MapKitOrigin,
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
		args := []string{"build"}
		if os.Getenv("GOCOVERDIR") != "" {
			args = append(args, "-cover")
		}
		args = append(args, "-o", tmpBin, ".")
		cmd := exec.Command("go", args...)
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
