// @title Zentrix Admin Service API
// @version 1.0
// @description Service Quản trị (xem dữ liệu sàn, tài chính, gói dịch vụ, hóa đơn, nhật ký và cờ tính năng) cho hệ thống Zentrix Affiliate.
// @BasePath /api/v1
// @tag.name Tenants & Members
// @tag.description Xem các sàn, thành viên, tài khoản MT chưa có chủ và xếp hạng đại lý F1 trong phạm vi của admin.
// @tag.name Operations
// @tag.description Theo dõi lệnh giao dịch, lệnh rút, sao kê, số liệu phân tích, cảnh báo, nhật ký và dữ liệu sàn bị từ chối.
// @tag.name Finance
// @tag.description Theo dõi công nợ của sàn, đối soát sao kê với lệnh đã ghi và khả năng chi trả của vault.<br>![Luồng đối soát và kiểm tra khả năng chi trả](flows/finance.svg)
// @tag.name Billing
// @tag.description Quản lý gói dịch vụ, thuê bao, mức dùng, hóa đơn và thanh toán của sàn.<br>![Luồng gói dịch vụ và hóa đơn](flows/billing.svg)
// @tag.name Feature Flags
// @tag.description Bật tắt tính năng cho toàn hệ thống hoặc riêng từng sàn.<br>![Luồng cờ tính năng](flows/feature-flags.svg)
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
package http
