# 04: M0 — Baseline hiệu năng Python

Status: ready-for-agent
Spec: ../spec.md

## Mục tiêu
Có số đo để chứng minh lợi ích của việc port và đặt mục tiêu thực tế.

## Phạm vi
- Bot load test tự động: tạo N phòng 4v4 trên server Python (bản sao DB), đo thời gian xử lý tick của thread `shared-battle`, CPU, RAM.
- Tìm số phòng/CCU mà tick > 20ms (p99).
- Báo cáo ngắn `tools/golden_capture/baseline.md` kèm cấu hình máy.

## Tiêu chí nghiệm thu
- Có bảng: số phòng → p50/p99 tick time, CPU, RAM.
- Xác định rõ ngưỡng lag của Python.
- Không sửa `server/`.

## Comments
