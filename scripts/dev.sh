#!/usr/bin/env bash
# ==============================================================================
# Zentrix Backend - Complete One-Command Local Development Environment
# Starts Infra (Postgres, Redis, Anvil, Ingress) -> Migrates DB -> Seeds Personas
# -> Deploys Contracts on Anvil -> Launches Broker Simulator (:9100) & Server (:8080)
# ==============================================================================
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

GREEN='\033[0;32m'
RED='\033[0;31m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
NC='\033[0m'

SETUP_ONLY=false
if [[ "${1:-}" == "--setup-only" ]]; then
    SETUP_ONLY=true
fi

echo -e "${BLUE}==============================================================================${NC}"
echo -e "${BLUE}  🚀 Starting Zentrix Backend Local Environment${NC}"
echo -e "${BLUE}==============================================================================${NC}"

# 1. RSA JWT Keys
echo -e "\n${YELLOW}[1/6] Checking JWT RSA Keys...${NC}"
make jwt-keys

# 2. Infra Containers (Postgres, Redis, Anvil, Ingress)
echo -e "\n${YELLOW}[2/6] Starting Docker Infra (Postgres, Redis, Anvil, Ingress)...${NC}"
docker compose up -d postgres redis anvil ingress
# Ensure containerized monoservice instances are stopped so host server has exclusive port/control
docker compose stop server-blue server-green server-staging 2>/dev/null || true

# 3. Wait for Postgres to be healthy
echo -e "\n${YELLOW}[3/6] Waiting for PostgreSQL to be healthy...${NC}"
for i in {1..30}; do
    if docker exec zentrix-postgres pg_isready -U admin -d zentrix >/dev/null 2>&1; then
        echo -e "  [${GREEN}OK${NC}] PostgreSQL is ready!"
        break
    fi
    sleep 1
done

# 4. Run Migrations
echo -e "\n${YELLOW}[4/6] Running Database Migrations...${NC}"
make migrate

# 5. Seed Broker Tenant & Personas (F0, F1, F2)
echo -e "\n${YELLOW}[5/6] Seeding Broker Tenant & Personas (F0, F1, F2)...${NC}"
make sim-setup

# 6. Deploy Smart Contracts on Anvil (if needed)
echo -e "\n${YELLOW}[6/6] Checking Smart Contract Vault on Anvil (:8545)...${NC}"
VAULT_ADDR="${VAULT_CONTRACT_ADDRESS:-0x6d0822197409864f2e6b386c8059f6fb8a9d3354}"
CAST="${HOME}/.foundry/bin/cast"

if command -v cast >/dev/null 2>&1; then
    CAST="$(command -v cast)"
fi

if [ -x "$CAST" ]; then
    VAULT_CODE=$("$CAST" code "$VAULT_ADDR" --rpc-url http://127.0.0.1:8545 2>/dev/null || echo "0x")
    if [ "$VAULT_CODE" = "0x" ] || [ -z "$VAULT_CODE" ]; then
        echo -e "  [${YELLOW}INFO${NC}] Vault contract not found on Anvil. Deploying..."
        DEPLOYER_ADDR="0xa5031deAADdeD68729a81189b2CAEf20e9f985b5"
        "$CAST" rpc anvil_setBalance "$DEPLOYER_ADDR" 0x56BC75E2D63100000 --rpc-url http://127.0.0.1:8545 >/dev/null 2>&1 || true
        if [ -d "../zentrix-contract" ]; then
            (cd ../zentrix-contract && bash script/deploy-testnet.sh) || echo "  [WARN] Contract deployment failed; verify foundry config"
        fi
    else
        echo -e "  [${GREEN}OK${NC}] Vault Smart Contract active at ${CYAN}$VAULT_ADDR${NC}"
    fi
else
    echo -e "  [${YELLOW}WARN${NC}] foundry 'cast' not installed; skipped on-chain contract check"
fi

echo -e "\n${GREEN}==============================================================================${NC}"
echo -e "${GREEN}  ✅ Setup completed successfully!${NC}"
echo -e "${GREEN}==============================================================================${NC}"

if [ "$SETUP_ONLY" = true ]; then
    exit 0
fi

echo -e "\n${CYAN}Starting runtime processes...${NC}"
echo -e "  - Broker Simulator:  ${GREEN}http://127.0.0.1:9100${NC}"
echo -e "  - Zentrix Monolith:  ${GREEN}http://127.0.0.1:8080${NC}"
echo -e "  - Nginx Ingress:     ${GREEN}http://127.0.0.1:8000${NC}"
echo -e "  - Press ${RED}Ctrl+C${NC} to terminate both gracefully.\n"

# Stop existing running instance on 9100 if any
pkill -f "tools/broker-sim" 2>/dev/null || true

# Start Broker Simulator in background
set -a
# shellcheck disable=SC1091
[ -f .sim.env ] && source .sim.env
set +a
go run ./tools/broker-sim &
SIM_PID=$!

cleanup() {
    echo -e "\n${YELLOW}Shutting down runtime services...${NC}"
    kill "$SIM_PID" 2>/dev/null || true
    wait "$SIM_PID" 2>/dev/null || true
    echo -e "${GREEN}All services stopped cleanly.${NC}"
}
trap cleanup EXIT INT TERM

# Start Monoservice in foreground
AUTH_JWT_PRIVATE_KEY_FILE="${ROOT_DIR}/.keys/jwt_private.pem" \
AUTH_JWT_PUBLIC_KEY_FILE="${ROOT_DIR}/.keys/jwt_public.pem" \
go run ./cmd/server
