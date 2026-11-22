# 17: M7 — Hardening và ngày mở cửa (epic)

Status: needs-triage
Blocked by: 13, 14, 15, 16
Spec: ../spec.md

## Mục tiêu
Sẵn sàng mở public.

## Phạm vi
- Load test, soak test, metrics/alert, backup Postgres, reverse proxy/chống DDoS, TLS, checklist mở cửa.

## Tiêu chí nghiệm thu
- 2000 CCU (~250 phòng 4v4 + lobby) trên 8 vCPU/16GB: p99 tick latency < 5ms, CPU < 70%.
- Soak 24h không rò goroutine; backup/restore Postgres thử thành công.
- Checklist mở cửa được duyệt.

## Comments
- Epic: sẽ tách thành ticket nhỏ khi tới lượt.
