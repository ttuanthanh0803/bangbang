---
status: accepted
---
# Một process Go + một Postgres

Một binary Go chạy Sixcube TCP (`:49119`), Flash Policy (`:41843`), HTTP CAPI (`:19083`), lobby và mọi Arena; Postgres riêng. Không multi-node (không message bus cho presence/chat/guild/matchmaking/world boss). `BattleManager` chỉ giao tiếp qua interface/message để có thể tách battle node sau này (khoảng >3000 CCU) mà không viết lại.

## Considered Options
- **Multi-node ngay:** scale gần như vô hạn nhưng công sức gấp 2–3 lần và cần Redis/NATS. Loại cho đợt này.

## Consequences
Server sập là toàn bộ game sập; nâng cấp bằng máy mạnh hơn. Mục tiêu nghiệm thu: 2000 CCU trên 8 vCPU/16GB.
