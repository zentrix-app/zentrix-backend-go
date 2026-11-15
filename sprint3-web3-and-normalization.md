# Sprint 3 Plan: Web3 BSC Integration & Identifier Normalization

**Task Slug:** `sprint3-web3-and-normalization`  
**Status:** Completed (100% Verified)  
**Primary Agent:** `backend-specialist`  
**Target:** 
1. Implement real `BscChainClient` connecting to BSC RPC Node via `go-ethereum/ethclient` for USDT BEP-20 transfers.
2. Provide local ECDSA signing, nonce management, receipt polling, and hot wallet BNB/USDT balance queries.
3. Normalize service identifier `contracts.ServiceWallet` from `"wallet_svc"` to `"wallet-svc"`.
4. Ensure 100% monorepo build and test pass rate.

---

## 1. Context & Technical Scope

### 1.1 Task 3.1: Service Identifier Normalization (`contracts.ServiceWallet`) (Resolved)
- In [pkg/core/contracts/services.go](file:///home/dev/orca/workspaces/zentrix-backend-go/dev/pkg/core/contracts/services.go#L6), `ServiceWallet` was `"wallet_svc"` with underline, whereas all other services used hyphen (`auth-svc`, `broker-svc`, `payout-svc`, `notification-svc`).
- Normalized `contracts.ServiceWallet` to `"wallet-svc"`.
- Updated `services/wallet-svc/module/module.go` and associated unit tests.

### 1.2 Task 3.2, 3.3, 3.4: BSC Chain Client (`services/payout-svc`) (Resolved)
- Implemented `BscChainClient` in [services/payout-svc/internal/blockchain/bsc_client.go](file:///home/dev/orca/workspaces/zentrix-backend-go/dev/services/payout-svc/internal/blockchain/bsc_client.go):
  - Local ECDSA `secp256k1` signer deriving the hot wallet public address.
  - BEP-20 USDT transfer ABI encoding (`transfer(address,uint256)`: method ID `0xa9059cbb`).
  - BEP-20 18 decimals support with `DecimalToBigInt` and `BigIntToDecimal`.
  - Gas price handling with BSC 3 gwei minimum constraint.
  - Safe gas limit (100,000 for BEP-20 transfer).
  - Broadcast handling: translates permanent EVM reverts to `ErrRejected`, treats "already known" mempool status as non-failing.
  - Receipt query with confirmation depth checking.
  - Native Gas (BNB) & BEP-20 USDT contract balance queries (`balanceOf(address)`: method ID `0x70a08231`).
  - Unit tests in [bsc_client_test.go](file:///home/dev/orca/workspaces/zentrix-backend-go/dev/services/payout-svc/internal/blockchain/bsc_client_test.go) with 100% pass rate.
  - Wired into `payout-svc` module with seamless switching between "mock" and "bsc" modes, plus `WithChainClient` option.

---

## 2. Architecture & Design Specification

```mermaid
flowchart TD
    subgraph PayoutChain["BSC EVM Integration Architecture"]
        PayoutService["payout_service.go"] --> ChainClientInterface["blockchain.ChainClient (Interface)"]
        
        ChainClientInterface -.->|Mode: mock| MockClient["MockChainClient"]
        ChainClientInterface -.->|Mode: bsc| BscClient["BscChainClient"]
        
        BscClient -->|SignTransfer| Signer["ECDSA Signer (Local secp256k1)"]
        BscClient -->|Broadcast| RPC["BSC RPC Node (ethclient)"]
        BscClient -->|GetReceipt| Receipts["TransactionReceipt + BlockNumber"]
        BscClient -->|GetHotWalletBalance| Balances["BalanceAt (BNB) + balanceOf (USDT)"]
    end
```

---

## 3. Detailed Task Breakdown

| # | Task | Affected Files | Verification Criteria | Status |
|---|---|---|---|---|
| **3.1** | Normalize `contracts.ServiceWallet` to `"wallet-svc"` | `pkg/core/contracts/services.go`, `services/wallet-svc/...` | All services consistently use hyphen; tests pass. | ✅ Done |
| **3.2** | Implement `BscChainClient` in `payout-svc` | `services/payout-svc/internal/blockchain/bsc_client.go` | Implements `ChainClient` with ERC20/BEP20 transfer, balance check, receipt parsing. | ✅ Done |
| **3.3** | Write unit tests for `BscChainClient` | `services/payout-svc/internal/blockchain/bsc_client_test.go` | Tests ABI encoding, decimal math, receipt status, and signing. | ✅ Done |
| **3.4** | Wire `BscChainClient` into `payout-svc` module | `services/payout-svc/module/module.go`, `config.go` | Supports both "mock" and "bsc" modes seamlessly. | ✅ Done |
| **3.5** | Full monorepo verification & build | `go test ./...`, `go build ./cmd/server` | 100% tests pass and clean build across all 10 modules. | ✅ Done |

---

## 4. Verification & Safety Results

- `go test -v ./services/payout-svc/internal/blockchain/...`: **100% PASS** (all 6 tests).
- `go test ./pkg/core/... ./cmd/server/... ./services/...`: **100% PASS** across all modules.
- `go build -o /dev/null ./cmd/server`: **Clean compilation**.
