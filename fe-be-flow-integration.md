# Plan: Tích hợp Toàn diện Flow Frontend -> Backend (Gỡ bỏ Mock Data)

**Mục tiêu:** Thay thế 100% dữ liệu mock trên Frontend (`zentrix-frontend`) bằng dữ liệu thật trả về từ Backend Monoservice (`zentrix-backend-go`), hoàn thiện flow nghiệp vụ End-to-End từ Auth, Wallet, Network cho đến Dashboard.

---

## 🗺️ Lộ Trình Triển Khai (3 Giai Đoạn)

### Giai Đoạn 1: Cốt Lõi Tài Chính & Ví (Wallet Center) ✅ [COMPLETED]
- **Mục tiêu:** Trang `/dashboard/wallet` hiển thị số dư, ví nhận tiền EVM, gửi yêu cầu rút tiền và xem lịch sử rút tiền thật từ Go Backend.
- **Backend Tasks (`services/wallet-svc`):**
  - [x] Thêm phương thức `ListByTenantUserID(ctx, tenantID, tenantUserID, limit, offset)` vào `WithdrawalRepository`.
  - [x] Bổ sung `ListWithdrawals` vào `WithdrawalService` và HTTP handler `GET /api/v1/wallet/withdrawals`.
  - [x] Cập nhật `services/wallet-svc/internal/http/routes.go` để đăng ký routes `wallet.GET("/withdrawals", ...)` và `wallet.GET("/withdrawals/:tenantId/:tenantUserId", ...)`.
  - [x] Seed sẵn dữ liệu mẫu cho 4 Personas (F0 Minh, F1 Lan, F2 Hùng, F2 Unlinked Khoa) trong PostgreSQL via `scripts/postgres/seed_personas.sql`.
  - [x] Viết Unit Test cho handler và service mới (`TestWithdrawalHandler_ListWithdrawals` - 100% pass).
- **Frontend Tasks (`zentrix-frontend`):**
  - [x] Cập nhật `src/lib/gateway/generic-proxy.ts` để tự động unwrap chuẩn `{ code, message, data }` từ Go Monoservice.
  - [x] Cập nhật `src/components/layout/portal-shell-mock.ts` tích hợp mapping `tenantId` và `tenantUserId` cho các personas.
  - [x] Cập nhật `src/features/wallet-center/service.ts` và `queries.ts` chuẩn hóa response DTOs và query keys.
  - [x] Cập nhật `src/features/wallet-center/components/wallet-view.tsx` sang Client Component sử dụng TanStack React Query (`useWalletBalances`, `usePayoutWallets`, `useWithdrawalsHistory`).
  - [x] Tích hợp form `WithdrawForm` gọi mutation `useCreateWithdrawal` khi người dùng bấm rút tiền.
  - [x] `bun run build` đạt 100% pass với Turbopack (0 type errors, 0 lint errors).

---

### Giai Đoạn 2: Mạng Lưới Phân Tầng & Hợp Đồng (Network Tree & R1/R2) ✅ [COMPLETED]
- **Mục tiêu:** Trang `/dashboard/network` hiển thị đúng cây downline và tỷ lệ chia hoa hồng R1/R2 thật từ database.
- **Backend Tasks (`services/wallet-svc`):**
  - [x] Bổ sung thông tin enriched (Tên, Email, Số tài khoản MT5) vào `tenant_user_repository.go` qua `LEFT JOIN users` và subquery `trading_accounts`.
  - [x] Bổ sung API lấy danh sách unlinked traders `FindUnlinkedByTenant` cho quản trị F0.
  - [x] Cập nhật `tree_handler.go` trả về cấu trúc `{ viewer, downlines, unlinked }` khi F0 truy cập.
  - [x] Rà soát và kiểm tra phân quyền chặt chẽ theo vai trò (F0 xem toàn cây + unlinked, F1 chỉ xem nhánh con, F2 bị cấm 403 Forbidden).
  - [x] Kiểm tra và kiểm thử live các endpoints hợp đồng R1 (`POST /agreements/r1`), R2 (`POST /agreements/r2`) và lịch sử (`GET /agreements/history/:tenantId/:ruleType`).
  - [x] Chạy kiểm thử Go: `go test ./services/wallet-svc/...` đạt 100% pass.
- **Frontend Tasks (`zentrix-frontend`):**
  - [x] Cập nhật `src/lib/gateway/generic-proxy.ts` tích hợp tự động dev admin token và unwrap envelope response `{ status_code, data }`.
  - [x] Tối ưu `src/lib/services/base.service.ts` tự động bóc tách envelope đa tầng.
  - [x] Cài đặt `NetworkService` (`src/features/network/service.ts`) kết nối đầy đủ các API cây downlines, R1/R2 agreements, referral link.
  - [x] Xây dựng TanStack Query hooks trong `src/features/network/queries.ts` (`useNetworkOverview`, `useBranchOverview`, `useSetR1`, `useSetR2`, `useLinkReferral`).
  - [x] Chuyển đổi `NetworkView` (F0) và `BranchView` (F1) sang Client Components dùng React Query, tích hợp mutation lưu tỷ lệ R1/R2 với optimistic update và notification toast.
  - [x] Đấu nối mã giới thiệu (referral code) và nút copy link mời thật vào `BranchInviteButton`.
  - [x] Viết unit tests cho `NetworkService` và React Query keys (`tests/unit/network-service.test.ts` - 5/5 pass).
  - [x] Kiểm thử toàn bộ Frontend: `bun run typecheck` (0 errors), `bun test` (162/162 tests pass), `bun run lint` (0 errors).

---

### Giai Đoạn 3: Sàn Giao Dịch, Báo Cáo & Tổng Quan (Exchange Manager, Trades, Overview) ✅ [COMPLETED]
- **Mục tiêu:** Màn hình `/dashboard/overview`, `/dashboard/exchange-manager`, `/dashboard/trades/[ticket]` nhận dữ liệu thống kê thật từ database.
- **Backend Tasks:**
  - [x] Seed dữ liệu giao dịch mẫu (`transactions` và `commission_transactions`) vào database cho ticket `88812345` (kèm clawback scalping 20%), `88812346` và `88812347`.
  - [x] Bổ sung DTOs chi tiết lệnh (`TradeDetailResponse`, `TradeListItem`, `OverviewAnalyticsResponse`) trong `dto/trade_query_dto.go`.
  - [x] Mở rộng `TransactionRepository` với các hàm `FindClawbackByOriginalID`, `ListByTenant`, `ListByDownlines`, `ListByTenantUser`, `GetTradingAccountNumber`.
  - [x] Cài đặt `TradeQueryService` phân quyền xem lệnh chính xác theo vai trò (F0 toàn cây scope `exchange`, F1 nhánh con scope `branch` ẩn F0, F2 lệnh riêng scope `own`).
  - [x] Đăng ký endpoints trong `wallet-svc`:
    - `GET /api/v1/wallet/trades/:tenantId/:tenantUserId/:ticket`
    - `GET /api/v1/wallet/trades/:ticket`
    - `GET /api/v1/wallet/trades/:tenantId/:tenantUserId`
    - `GET /api/v1/analytics/overview` và `GET /api/v1/wallet/analytics/overview/:tenantId/:tenantUserId`
  - [x] Đăng ký endpoint sàn giao dịch trong `broker-svc`: `GET /api/v1/brokers` trả về danh sách broker thật (Exness, Binance, Bybit, OKX).
  - [x] Viết unit tests handler `trade_query_handler_test.go` đạt 100% pass.
  - [x] Kiểm thử toàn bộ Backend Go: `go test` trên 6 modules đạt 100% PASS.
- **Frontend Tasks (`zentrix-frontend`):**
  - [x] Cập nhật `TradesService` (`src/features/trades/service.ts`) kế thừa `BaseService('/api/wallet')`, gọi endpoint thật và parse chuẩn xác kiểu dữ liệu.
  - [x] Cập nhật `TradeDetailPage` (`src/app/dashboard/trades/[ticket]/page.tsx`) nạp dữ liệu trade thật từ `tradesService.getTrade`.
  - [x] Cập nhật `HomeService` (`src/features/home/service.ts`) kế thừa `BaseService('/api/wallet')`, lấy số liệu KPI, balance và volume thật từ backend.
  - [x] Cập nhật `HomeView`, `HomeViewF1`, `HomeViewF2`, `HomeViewF2Unlinked` kết nối `HomeService`.
  - [x] Đấu nối `BrokerService` trong `exchange-manager` với `GET /api/v1/brokers`.
  - [x] Viết unit tests `tests/unit/trades-service.test.ts` kiểm thử tích hợp (5/5 pass).
  - [x] Toàn bộ test suite Frontend: `bun test` 167/167 pass, `bun run typecheck` 0 errors, `bun run lint` 0 errors.

---

## 🧪 Ma Trận Kiểm Thử & Nghiệm Thu
1. **BE Verification:** `go test ./services/wallet-svc/...` đạt 100% pass.
2. **FE Verification:** `bun run build` hoặc `bun run lint` trên `zentrix-frontend` không có lỗi type/lint.
3. **E2E Flow:** Đăng nhập User -> Vào Wallet Center -> Số dư hiển thị khớp DB -> Yêu cầu rút tiền -> Record xuất hiện trong bảng `withdrawals` ở DB Postgres và hiển thị ngay trên bảng lịch sử UI.
