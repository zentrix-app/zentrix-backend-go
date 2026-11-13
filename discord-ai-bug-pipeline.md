# Discord-to-GitHub Autonomous Bug Triage & Self-Healing Pipeline

## Goal
Xây dựng pipeline tự động hóa khép kín: Người dùng báo bug trên Discord → Bot triage & verify với source code → Tự động tạo GitHub Issue gắn nhãn `ai-handle` → On-prem Agent trên server bắt issue, sửa code trong sandbox, chạy test và mở Pull Request, sau đó cập nhật tiến độ về Discord.

## Tasks
- [x] Task 1: Khởi tạo Discord Bot với Slash Command `/bug` & Modal form thu thập thông tin có cấu trúc (Steps, Logs, Expected vs Actual) → Verify: Source TypeScript hoàn thành tại `zentrix-discord-bot/dev`, build sạch sẽ `npm run build`.
- [ ] Task 2: Phát triển module Codebase Triage (ripgrep/AST/repo map) để phân tích stack trace, định vị file/line nghi vấn và check trùng lặp issue → Verify: Chạy thử nghiệm với 1 log lỗi mẫu, module trích xuất đúng file và dòng code liên quan.
- [x] Task 3: Tích hợp GitHub REST API để tạo Issue theo template chuẩn Markdown kèm phân tích triage và gán nhãn `ai-handle` → Verify: Đã code module Octokit tại `src/services/github.ts` gán nhãn `ai-handle`.
- [x] Task 4: Gắn Trigger File `.github/workflows/ai-handle.yml` lắng nghe sự kiện `issues.labeled` trên Self-Hosted Runner → Verify: File workflow đã được tạo sẵn trong `zentrix-backend-go/.github/workflows/ai-handle.yml`.
- [ ] Task 5: Dựng Docker Sandbox Runner cho On-prem Execution Agent (chứa git repo clone, toolchain kiểm thử, LLM agent loop) → Verify: Khởi động container sandbox, thực hiện `git checkout -b fix/issue-xxx` và chạy thử một tác vụ AI patch mẫu.
- [x] Task 6: Tích hợp quy trình kiểm thử tự động (Test & Lint Gate) trong workflow trước khi cho phép tạo PR → Verify: Step `go test ./...` được tích hợp trong `.github/workflows/ai-handle.yml`.
- [ ] Task 7: Tự động mở GitHub Pull Request kèm liên kết `Closes #issue_id` và gửi webhook phản hồi kết quả về Discord Thread ban đầu → Verify: Discord Thread nhận được thông báo kèm URL của Pull Request vừa được tạo.

## Done When
- [ ] Người dùng submit bug trên Discord → Bot tự động tạo GitHub Issue có nhãn `ai-handle`.
- [ ] On-prem Agent tự động nhận task, tạo branch, sửa lỗi, pass unit test và mở PR thành công.
- [ ] Discord Thread nhận được link PR phản hồi hoàn chỉnh.

## Edge Cases & Notes
- **Rate Limiting & Spam Prevention**: Tránh để user spam `/bug` làm nghẽn hàng đợi LLM và server sandbox.
- **Sandbox Security**: Môi trường On-prem Agent phải chạy Docker non-root, cô lập mạng nội bộ để tránh AI execute lệnh nguy hiểm (RCE).
- **Human-in-the-Loop**: Pull Request luôn ở trạng thái Review (không auto-merge vào main).
