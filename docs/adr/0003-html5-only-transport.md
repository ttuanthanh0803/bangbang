---
status: superseded by ADR-0009
---
# Chỉ hỗ trợ HTML5 (WebSocket), bỏ Flash TCP

> **Superseded:** Quyết định này đã được thay thế bởi [ADR-0009](./0009-flash-first-transport.md) (tập trung Flash client qua Sixcube TCP + Policy + HTTP CAPI, ngừng dùng HTML5 client).

Flash Player đã bị khai tử; player public chỉ vào qua HTML5. Server Go chỉ phục vụ HTTP + WebSocket (wss/TLS) nối thẳng vào session, payload vẫn là giao thức Sixcube. Bỏ TCP 49119 và policy server :843.

## Considered Options
- **Giữ cả Flash TCP:** thêm 1 transport, 1 framing, cổng 843 (cần root), plaintext, gấp đôi ma trận test. Loại.

## Consequences
Python hiện có bridge WS → TCP nội bộ (thêm 1 hop, 2 thread/kết nối); trong Go hop này biến mất. WS đi qua reverse proxy/CDN được. Giữ các lớp kiểm của `html5_bridge.py`: Origin, SessionLease, `ALLOWED_MESSAGES`, validator payload.
