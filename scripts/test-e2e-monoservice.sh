#!/usr/bin/env bash
# ==============================================================================
# Zentrix Monoservice End-to-End (E2E) Smoke & Integration Test Suite
# ==============================================================================
# Usage:
#   ./scripts/test-e2e-monoservice.sh [BASE_URL] [DIRECT_URL]
# Example:
#   ./scripts/test-e2e-monoservice.sh http://127.0.0.1:8000 http://127.0.0.1:8081
# ==============================================================================

set -euo pipefail

BASE_URL="${1:-http://127.0.0.1:8000}"
DIRECT_URL="${2:-}"
PASS_COUNT=0
FAIL_COUNT=0

GREEN='\033[0;32m'
RED='\033[0;31m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

echo -e "${BLUE}==============================================================================${NC}"
echo -e "${BLUE}  Zentrix Monoservice E2E Verification Suite${NC}"
echo -e "${BLUE}  Target: ${BASE_URL}${NC}"
echo -e "${BLUE}==============================================================================${NC}"

assert_status() {
    local test_name="$1"
    local expected_status="$2"
    local actual_status="$3"
    local response_body="$4"

    if [ "$actual_status" -eq "$expected_status" ]; then
        echo -e "  [${GREEN}PASS${NC}] $test_name (HTTP $actual_status)"
        PASS_COUNT=$((PASS_COUNT + 1))
    else
        echo -e "  [${RED}FAIL${NC}] $test_name (Expected HTTP $expected_status, got $actual_status)"
        echo -e "         Response: $response_body"
        FAIL_COUNT=$((FAIL_COUNT + 1))
    fi
}

# --- Step 1: Health Check ---
echo -e "\n${YELLOW}Step 1: Testing Health Endpoint (/health)...${NC}"
RES=$(curl -s -w "\n%{http_code}" "${BASE_URL}/health" || echo -e "\n000")
BODY=$(echo "$RES" | sed '$d')
STATUS=$(echo "$RES" | tail -n1)
assert_status "Monoservice Health Endpoint" 200 "$STATUS" "$BODY"

# --- Step 2: Metrics Access Control via Ingress ---
echo -e "\n${YELLOW}Step 2: Testing Prometheus Metrics Access Control (/metrics)...${NC}"
RES=$(curl -s -w "\n%{http_code}" "${BASE_URL}/metrics" || echo -e "\n000")
BODY=$(echo "$RES" | sed '$d')
STATUS=$(echo "$RES" | tail -n1)
if [[ "${BASE_URL}" == *":8000"* || "${BASE_URL}" == *":8001"* ]]; then
    assert_status "Ingress blocks public /metrics with 403" 403 "$STATUS" "$BODY"
else
    assert_status "Direct Prometheus Metrics Endpoint" 200 "$STATUS" "$BODY"
fi

if [[ -n "${DIRECT_URL}" ]]; then
    RES=$(curl -s -w "\n%{http_code}" "${DIRECT_URL}/metrics" || echo -e "\n000")
    BODY=$(echo "$RES" | sed '$d')
    STATUS=$(echo "$RES" | tail -n1)
    assert_status "Direct /metrics returns 200" 200 "$STATUS" "$BODY"
    if echo "$BODY" | grep -q "zentrix_server_http_requests_total" && echo "$BODY" | grep -q "db_pool_max_connections"; then
        echo -e "  [${GREEN}PASS${NC}] Shared monoservice & DB pool metrics present"
        PASS_COUNT=$((PASS_COUNT + 1))
    else
        echo -e "  [${RED}FAIL${NC}] Missing shared monoservice or DB pool metrics"
        FAIL_COUNT=$((FAIL_COUNT + 1))
    fi
fi

# --- Step 3: JWKS Security Endpoint ---
echo -e "\n${YELLOW}Step 3: Testing Public Key Discovery (/.well-known/jwks.json)...${NC}"
RES=$(curl -s -w "\n%{http_code}" "${BASE_URL}/.well-known/jwks.json" || echo -e "\n000")
BODY=$(echo "$RES" | sed '$d')
STATUS=$(echo "$RES" | tail -n1)
assert_status "JWKS Discovery Endpoint" 200 "$STATUS" "$BODY"
if echo "$BODY" | grep -q "keys"; then
    echo -e "  [${GREEN}PASS${NC}] JWKS contains public key sets"
    PASS_COUNT=$((PASS_COUNT + 1))
else
    echo -e "  [${RED}FAIL${NC}] JWKS missing keys property"
    FAIL_COUNT=$((FAIL_COUNT + 1))
fi

# --- Step 4: Auth Protected Endpoints Guard (Missing JWT) ---
echo -e "\n${YELLOW}Step 4: Testing Authorization Guard on Protected Routes...${NC}"
for path in \
    "/api/v1/auth/me" \
    "/api/v1/wallet/withdrawals" \
    "/api/v1/wallet/tree/me" \
    "/api/v1/payouts/hot-wallet/balance" \
    "/api/v1/notifications"; do
    RES=$(curl -s -w "\n%{http_code}" "${BASE_URL}${path}" || echo -e "\n000")
    BODY=$(echo "$RES" | sed '$d')
    STATUS=$(echo "$RES" | tail -n1)
    assert_status "Protected route ${path} rejects unauthenticated request" 401 "$STATUS" "$BODY"
done

# --- Step 5: Deprecated Legacy Login Guard ---
echo -e "\n${YELLOW}Step 5: Testing Deprecated Legacy Login (/api/v1/auth/login)...${NC}"
RES=$(curl -s -w "\n%{http_code}" -X POST "${BASE_URL}/api/v1/auth/login" \
    -H "Content-Type: application/json" \
    -d '{"email":"user@example.com","password":"secret"}' || echo -e "\n000")
BODY=$(echo "$RES" | sed '$d')
STATUS=$(echo "$RES" | tail -n1)
assert_status "Legacy /auth/login returns 410 Gone" 410 "$STATUS" "$BODY"

# --- Summary ---
echo -e "\n${BLUE}==============================================================================${NC}"
echo -e "${BLUE}  Test Execution Summary${NC}"
echo -e "${BLUE}==============================================================================${NC}"
echo -e "  Total Tests Passed: ${GREEN}${PASS_COUNT}${NC}"
echo -e "  Total Tests Failed: ${RED}${FAIL_COUNT}${NC}"

if [ "$FAIL_COUNT" -eq 0 ]; then
    echo -e "\n${GREEN}==> All Monoservice E2E Verification Tests Passed!${NC}\n"
    exit 0
else
    echo -e "\n${RED}!! Some E2E tests failed. Please inspect logs above.${NC}\n"
    exit 1
fi
