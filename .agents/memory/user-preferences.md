---
type: user
created: 2026-07-18
updated: 2026-11-16
---

# User Preferences

## Git Workflow
- **No Auto Git Commits**: Tuyệt đối không tự động chạy lệnh `git commit` hay `git push`. Mọi commit và push đều do user tự thực hiện thủ công ("prevent auto commit to git, i will manually commit").

## Communication Style & Language
- **Language**: Trao đổi, giải thích và báo cáo với user bằng **Tiếng Việt**.
- **Code & Comments**: Giữ toàn bộ code, biến, struct, log message, git message và comment trong code bằng **Tiếng Anh**.
- **Tone**: Ngắn gọn, súc tích, đi thẳng vào giải pháp kỹ thuật, tránh rườm rà.

## Development Environment
- **Operating System**: Linux bash.
- **Monorepo**: Go Workspace (`go.work`) kiến trúc Modular Monolith Monoservice (`cmd/server`), đồng thời giữ khả năng chạy độc lập từng module phục vụ debug.
