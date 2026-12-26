// @title Zentrix Partner Service API
// @version 1.0
// @description Service Đối tác: API chỉ đọc, khóa API và webhook cho hệ thống riêng của sàn.
// @BasePath /api/v1
// @tag.name API Keys
// @tag.description Quản trị cấp cao tạo, xem và thu hồi khóa API của từng sàn; khóa đầy đủ chỉ hiện một lần khi tạo.
// @tag.name Partner API
// @tag.description Hệ thống của sàn đọc lệnh, thành viên, hoa hồng và lệnh rút của chính sàn đó bằng khóa API.<br>![Luồng gọi API đối tác](flows/partner-api.svg)
// @tag.name Webhooks
// @tag.description Quản lý địa chỉ nhận webhook của sàn, theo dõi lịch sử gửi và gửi lại.<br>![Luồng gửi webhook](flows/webhooks.svg)
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
// @securityDefinitions.apikey PartnerKey
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and the partner API key (zx_live_...).
package http
