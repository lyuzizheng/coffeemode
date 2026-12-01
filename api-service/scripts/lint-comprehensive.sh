#!/usr/bin/env bash
# Comprehensive convention checks for CoffeeMode Go API Service.
# Enforces layering, logging, async, JSON, context-key, and documentation rules.
set -euo pipefail

ERRORS=0

pass() { printf '  ok: %s\n' "$1"; }
fail() { printf '  FAIL: %s\n' "$1" >&2; ERRORS=$((ERRORS + 1)); }

count_lines() {
  local input="$1"
  if [[ -z "$input" ]]; then
    echo "0"
  else
    printf '%s\n' "$input" | grep -c . || true
  fi
}

echo "--- CoffeeMode Go API convention checks ---"

# 1. Forbid hlog.* outside common/logger and main.go
HLOG_HITS=$(grep -rn "hlog\." handler/ middleware/ service/ dal/ common/ util/ config/ --include="*.go" 2>/dev/null \
  | grep -v "_test.go" \
  | grep -v "^common/logger/" || true)
if [[ "$(count_lines "$HLOG_HITS")" -gt 0 ]]; then
  fail "hlog.* used directly (use coffeemode-api/common/logger instead):"
  printf '%s\n' "$HLOG_HITS" | sed 's/^/    /' >&2
else
  pass "no direct hlog.* usage outside common/logger & main.go"
fi

# 2. Forbid raw go func() in service/
RAW_GO_HITS=$(grep -rnE '\bgo[[:space:]]+func[[:space:]]*\(' service/ --include="*.go" 2>/dev/null \
  | grep -v "_test.go" || true)
if [[ "$(count_lines "$RAW_GO_HITS")" -gt 0 ]]; then
  fail "raw go func() found in service/ (use util/async.Go or async.GoWithTimeout):"
  printf '%s\n' "$RAW_GO_HITS" | sed 's/^/    /' >&2
else
  pass "no raw go func() in service/"
fi

# 3. Forbid dal/ or integration/ imports in handler/
HANDLER_LAYER_HITS=$(grep -rnE '"coffeemode-api/(dal|integration)(/|")' handler/ --include="*.go" 2>/dev/null \
  | grep -v "_test.go" || true)
if [[ "$(count_lines "$HANDLER_LAYER_HITS")" -gt 0 ]]; then
  fail "handler/ imports dal/ or integration/ (layering: handler -> service -> dal):"
  printf '%s\n' "$HANDLER_LAYER_HITS" | sed 's/^/    /' >&2
else
  pass "handler/ respects layering (no dal/ or integration/ imports)"
fi

# 4. Forbid encoding/json in production code (use util/json.go / sonic)
ENC_JSON_HITS=$(grep -rn '"encoding/json"' . --include="*.go" 2>/dev/null \
  | grep -v "_test.go" \
  | grep -v "/dal/model/" || true)
if [[ "$(count_lines "$ENC_JSON_HITS")" -gt 0 ]]; then
  fail "encoding/json imported in production code (use util/json.go with bytedance/sonic):"
  printf '%s\n' "$ENC_JSON_HITS" | sed 's/^/    /' >&2
else
  pass "no encoding/json imports in production code"
fi

# 5. Forbid raw string keys in context.WithValue / ctx.Value
RAW_CTX_KEY_HITS=$(grep -rnE 'context\.WithValue\([^,]+,[[:space:]]*"[^"]+"|\.Value\("[^"]+"\)' . --include="*.go" 2>/dev/null \
  | grep -v "_test.go" || true)
if [[ "$(count_lines "$RAW_CTX_KEY_HITS")" -gt 0 ]]; then
  fail "raw string context key detected (use typed private keys in util/context.go or common/meta):"
  printf '%s\n' "$RAW_CTX_KEY_HITS" | sed 's/^/    /' >&2
else
  pass "no raw string context keys"
fi

# 6. Every service/<domain>/ package must have a README.md
MISSING_READMES=""
for dir in service/*/; do
  [[ -d "$dir" ]] || continue
  if [[ ! -f "${dir}README.md" ]]; then
    MISSING_READMES="${MISSING_READMES} ${dir}"
  fi
done
if [[ -n "$MISSING_READMES" ]]; then
  fail "service domain package(s) missing README.md:${MISSING_READMES}"
else
  pass "every service/<domain>/ package has a README.md"
fi

# 7. Parallel tests must not mutate global config.AppConfig
CONFIG_RACE_HITS=$(find . -name "*_test.go" -not -path "./vendor/*" -exec awk '
  function flush() {
    if (infunc && writes && parallel) print FILENAME ": " fname
  }
  /^func Test/ {
    flush()
    infunc = 1
    fname = $2
    writes = 0
    parallel = 0
    next
  }
  /^func / { infunc = 0 }
  infunc && /config\.AppConfig[[:space:]]*=[^=]/ { writes = 1 }
  infunc && /t\.Parallel\(\)/ { parallel = 1 }
  END { flush() }
' {} +)
if [[ "$(count_lines "$CONFIG_RACE_HITS")" -gt 0 ]]; then
  fail "parallel test(s) mutate global config.AppConfig:"
  printf '%s\n' "$CONFIG_RACE_HITS" | sed 's/^/    /' >&2
else
  pass "no parallel tests mutate config.AppConfig"
fi

echo ""
if [[ "$ERRORS" -gt 0 ]]; then
  echo "Convention checks FAILED with $ERRORS error(s)." >&2
  exit 1
fi
echo "All convention checks PASSED."
