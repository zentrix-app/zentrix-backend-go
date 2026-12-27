// @title Zentrix Compliance Service API
// @version 1.0
// @description Service Tuân thủ: xác minh danh tính (KYC) và yêu cầu hỗ trợ của thành viên.
// @BasePath /api/v1
// @tag.name KYC
// @tag.description Thành viên nộp hồ sơ định danh, quản trị xem và duyệt hoặc từ chối trong phạm vi sàn của mình.<br>![Luồng xác minh KYC](flows/kyc.svg)
// @tag.name Support
// @tag.description Thành viên gửi yêu cầu hỗ trợ, quản trị trả lời và đóng yêu cầu.<br>![Luồng yêu cầu hỗ trợ](flows/support.svg)
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
// @description Type "Bearer" followed by a space and JWT token.
package http
