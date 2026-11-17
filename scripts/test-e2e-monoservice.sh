#!/usr/bin/env bash
# ==============================================================================
# Zentrix Monoservice End-to-End (E2E) Smoke & Integration Test Suite
# ==============================================================================
# Usage:
#   ./scripts/test-e2e-monoservice.sh [BASE_URL]
# Example:
#   ./scripts/test-e2e-monoservice.sh http://127.0.0.1:8000 # Via Ingress
#   ./scripts/test-e2e-monoservice.sh http://127.0.0.1:8080 # Direct Monoservice
# ==============================================================================

set -euo pipefail

BASE_URL="${1:-http://127.0.0.1:8000}"
PASS_COUNT=0
FAIL_COUNT=0

GREEN='\033[0;32m'
RED='\033[0;31m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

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

# --- Step 2: Metrics Endpoint ---
echo -e "\n${YELLOW}Step 2: Testing Prometheus Metrics (/metrics)...${NC}"
RES=$(curl -s -w "\n%{http_code}" "${BASE_URL}/metrics" || echo -e "\n000")
BODY=$(echo "$RES" | sed '$d')
STATUS=$(echo "$RES" | tail -n1)
assert_status "Prometheus Metrics Endpoint" 200 "$STATUS" "$BODY"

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

# --- Step 4: Webhook HMAC Security Rejection ---
echo -e "\n${YELLOW}Step 4: Testing Broker Webhook Security (Invalid HMAC)...${NC}"
PAYLOAD='{"events":[]}'
RES=$(curl -s -w "\n%{http_code}" -X POST "${BASE_URL}/api/v1/brokers/webhooks/sim" \
    -H "Content-Type: application/json" \
    -H "X-Broker-Timestamp: $(date +%s)" \
    -H "X-Broker-Signature: invalid_signature_hash" \
    -d "$PAYLOAD" || echo -e "\n000")
BODY=$(echo "$RES" | sed '$d')
STATUS=$(echo "$RES" | tail -n1)
assert_status "Broker Webhook Rejects Invalid Signature" 401 "$STATUS" "$BODY"

# --- Step 5: Webhook Rejection with Missing Headers ---
echo -e "\n${YELLOW}Step 5: Testing Broker Webhook Security (Missing Headers)...${NC}"
RES=$(curl -s -w "\n%{http_code}" -X POST "${BASE_URL}/api/v1/brokers/webhooks/sim" \
    -H "Content-Type: application/json" \
    -d "$PAYLOAD" || echo -e "\n000")
BODY=$(echo "$RES" | sed '$d')
STATUS=$(echo "$RES" | tail -n1)
assert_status "Broker Webhook Rejects Missing Headers" 401 "$STATUS" "$BODY"

# --- Step 6: Auth Protected Endpoint Access Guard (Missing JWT) ---
echo -e "\n${YELLOW}Step 6: Testing Authorization Guard on Protected Routes...${NC}"
RES=$(curl -s -w "\n%{http_code}" "${BASE_URL}/api/v1/wallets/balances" || echo -e "\n000")
BODY=$(echo "$RES" | sed '$d')
STATUS=$(echo "$RES" | tail -n1)
assert_status "Protected Route Rejects Unauthenticated Request" 401 "$STATUS" "$BODY"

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
