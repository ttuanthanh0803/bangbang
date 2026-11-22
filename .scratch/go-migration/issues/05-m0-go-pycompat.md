# 05: M0 — Go pycompat

Status: ready-for-human
Spec: ../spec.md

## Mục tiêu
Thư viện `internal/pycompat` tái tạo ngữ nghĩa số học/cấu trúc dữ liệu của Python (xem spec §4).

## Phạm vi
- `Round` (half-to-even), `FloorDiv`, `Mod` theo Python, ép `int(float)` cắt về 0.
- Decimal context `prec=60`, `ROUND_HALF_UP` (ví dụ `cockroachdb/apd`) khớp `combat_math.py` kể cả phép chia.
- `OrderedMap` giữ thứ tự chèn.
- Test vector sinh từ Python (script sinh nằm trong `tools/golden_capture/`), gồm các ca biên (.5, số âm, giá trị sát ranh giới làm tròn).
- Khởi tạo `server-go/go.mod` nếu chưa có.

## Tiêu chí nghiệm thu
- `cd server-go && go test -race ./internal/pycompat/...` pass 100% với vector từ Python.
- Có benchmark cho các hàm hot path.

## Comments
- Cần cài Go 1.24+ (và Docker nếu ticket dùng Postgres) trước khi giao cho agent; hiện chưa có `go` trong môi trường.
