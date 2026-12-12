---
type: user
created: 2026-07-18
updated: 2026-12-12
---

# User Preferences

## Git Workflow
- **Auto Commit & Branch Mode (Temporary Override from 2026-12-12)**: Cho phép AI tự động `git commit` (và phát triển trực tiếp trên nhánh `dev`) cho đến khi có yêu cầu mới từ user.
- **Branch Protection**: Luôn giữ Git commit messages và PR descriptions bằng Tiếng Anh; tránh push/merge trực tiếp vào `master` nếu chưa qua PR hoặc xác nhận của user.

## Communication Style & Language
- **Language**: Trao đổi, giải thích và báo cáo với user bằng **Tiếng Việt**.
- **Code & Comments**: Giữ toàn bộ code, biến, struct, log message, git message và comment trong code bằng **Tiếng Anh**.
- **Tone**: Ngắn gọn, súc tích, đi thẳng vào giải pháp kỹ thuật, tránh rườm rà.

## Development Environment
- **Operating System**: Linux bash.
- **Monorepo**: Go Workspace (`go.work`) kiến trúc Modular Monolith Monoservice (`cmd/server`), đồng thời giữ khả năng chạy độc lập từng module phục vụ debug.
