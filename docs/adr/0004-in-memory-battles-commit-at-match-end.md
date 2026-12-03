---
status: accepted
---
# Trận sống trên RAM, commit một transaction khi kết trận

Python checkpoint `dump_arena` định kỳ và commit thưởng trong cùng transaction (`world_boss_store.checkpoint`, `pve_progress.complete`, `ranked_matches.checkpoint` trong `sixcube_server.py`), đồng thời `_rebase_clock` dùng dump/restore để dời mọi deadline khi pause. Go bỏ checkpoint giữa trận: lúc vào trận chỉ kiểm tra đủ stamina/vé và giữ khóa in-memory tối đa 1 trận/profile; stamina/vé cùng thưởng, ELO, tiến độ PvE, điểm World Boss chỉ bị trừ/cộng trong **một transaction duy nhất khi trận kết thúc hoặc người chơi rời/thua**, idempotent theo `match_id`. Server sập thì chưa ghi DB nên tự động hoàn 100% stamina/vé (không cần bảng `reserved_runs` hay job refund khi boot), không tính thua. Reconnect 120s áp dụng cho cả solo và multiplayer; arena nằm trong registry theo `profileID`, không gắn với kết nối.

## Consequences
- Không có crash-resume giữa trận (thay đổi hành vi có chủ đích).
- Mọi deadline phải nằm trong event heap hoặc kiểu `Deadline` đăng ký để `Arena.ShiftAll` không bỏ sót (xem spec §5); đây là ràng buộc cho cả 91 tank playable (cùng NPC/map actor).
- Arena không gọi store; `app/battle` commit khi nhận event kết trận.
