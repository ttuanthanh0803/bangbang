---
status: accepted
---
# Port toàn bộ server sang Go, chỉ ra mắt khi port 100%

Python bị GIL giới hạn 1 core và dùng 1 thread/kết nối, nên không đạt mục tiêu public server hàng nghìn CCU. Quyết định viết lại toàn bộ `server/` sang Go (`server-go/`) và chỉ mở public khi đã port 100% (91 tank playable — trừ `robo_actions.py` là NPC/map actor và `economy_actions.py` — mọi mode, PvE ch1–9, World Boss, guild); không có cutover người dùng, chỉ có "ngày mở cửa".

## Considered Options
- **Nuitka/PyInstaller đóng gói 1 file:** rẻ hơn nhiều nhưng không giải quyết CCU/GIL. Loại vì mục tiêu thật là CCU.
- **Chỉ viết lại tầng mạng bằng Go, giữ combat Python:** vẫn bị GIL ở phần nặng nhất. Loại.
- **Ra mắt từng phần:** bị loại vì dữ liệu người chơi reset và Python không chạy song song public (xem ADR-0002).

## Consequences
Khối lượng lớn (~83k dòng, trong đó ~33k dòng tank); cần baseline đo Python (ticket 04) để chứng minh lợi ích.
