# Runbook: TCP Gateway (VPS) + WireGuard + Cloudflare cho Flash

> Không ghi private key / secret vào file này.
> Gateway có thể là Oracle (hiện tại, ping ~200ms) hoặc VPS Việt Nam (mục tiêu, ping thấp hơn). Chỉ cần đổi A record `tcp`, không sửa code.

## 1. Kiến trúc

```
Flash client ─(A ms)─> VPS gateway (HAProxy) ─(B ms, WireGuard)─> Homelab (Go server)
Web/API: browser ─> Cloudflare ─> Tunnel ─> Homelab 127.0.0.1:19083
Assets : browser ─> assets.ttuanthanh.tech (R2)
```

Ping game ≈ A + B. Hiện tại Oracle↔Homelab B ≈ 96ms nên tổng gần 200ms.
Muốn ping thấp: dùng VPS gần (VN/SG) để B nhỏ, hoặc port-forward thẳng vào Homelab nếu có IP public (không CGNAT).

## 2. Kế hoạch IP và cổng

| Thành phần | Giá trị |
|---|---|
| WireGuard Homelab | `10.66.66.1/24` |
| WireGuard Gateway | `10.66.66.2/24` |
| WireGuard port | UDP `51820` (Homelab có `Endpoint=<gateway>:51820`, `PersistentKeepalive 25`) |
| Policy file Flash | TCP `843` và `41843` → Homelab `10.66.66.1:41843` |
| Game (sixcube) | TCP `49119` → Homelab `10.66.66.1:49119` |
| Web/API Go | `127.0.0.1:19083` (qua Cloudflare Tunnel) |

Cổng 843 là cổng mặc định Flash dùng để xin policy file, bắt buộc phải mở và chuyển tiếp sang 41843.

## 3. Firewall gateway (2 lớp)

1. Cloud console (Oracle Security List / firewall của nhà cung cấp VPS): mở TCP `843, 41843, 49119` và UDP `51820`.
2. iptables trên VPS:
   ```bash
   sudo iptables -I INPUT -p tcp -m multiport --dports 843,41843,49119 -j ACCEPT
   sudo iptables -I INPUT -p udp --dport 51820 -j ACCEPT
   sudo netfilter-persistent save
   ```

## 4. HAProxy (trên gateway)

```
defaults
  mode tcp
  timeout connect 5s
  timeout client 1h
  timeout server 1h

frontend policy
  bind *:843
  bind *:41843
  default_backend be_policy
frontend game
  bind *:49119
  default_backend be_game

backend be_policy
  server home 10.66.66.1:41843
backend be_game
  server home 10.66.66.1:49119
```

Chưa có `send-proxy`. Khi xong Ticket 01 (PROXY protocol), thêm `send-proxy-v2` vào cả hai `server` để Go thấy IP thật.

## 5. WireGuard

Homelab `/etc/wireguard/wg0.conf` (key để placeholder):
```
[Interface]
Address = 10.66.66.1/24
PrivateKey = <HOMELAB_PRIVATE_KEY>
[Peer]
PublicKey = <GATEWAY_PUBLIC_KEY>
Endpoint = <GATEWAY_PUBLIC_IP>:51820
AllowedIPs = 10.66.66.2/32
PersistentKeepalive = 25
```
Gateway: `Address = 10.66.66.2/24`, `ListenPort = 51820`, peer `AllowedIPs = 10.66.66.1/32`.
Kiểm tra: `wg show`, `ping 10.66.66.2`.

## 6. Cloudflare (domain `ttuanthanh.tech`)

- DNS `tcp` → A `<GATEWAY_PUBLIC_IP>`, **DNS only** (không proxy), TTL 1 phút.
- `bangbang` → Tunnel, Public Hostname trỏ HTTP `127.0.0.1:19083`, Proxied.
- `assets` → R2 bucket `bangbang-assets`.
- WAF Custom rule (Block): URI Path starts with `/admin` OR starts with `/api/admin` OR equals `/metrics`.
- SSL/TLS: Full. Speed → Rocket Loader: Off. Caching: Standard, không bật "Cache Everything".

## 7. Chạy server trên Homelab

[choi_ngay_go.sh](../../choi_ngay_go.sh) đã export sẵn: `BB_ADVERTISE_HOST=tcp.ttuanthanh.tech`, `BB_SECURE_COOKIES=true`, `BB_ASSET_R2_URL`. Không bật `--enable-admin-buff` khi public.

## 8. Chuyển sang VPS Việt Nam

1. Cài WireGuard + HAProxy như mục 3–5 (IP gateway `10.66.66.2`).
2. Sửa `Endpoint` trên Homelab thành IP VPS mới, `wg-quick down/up wg0`.
3. Sửa A record `tcp` sang IP VPS mới (TTL 1 phút nên có hiệu lực nhanh).
4. Đo lại: `ping 10.66.66.2` (đoạn B) và ping từ máy chơi đến VPS (đoạn A).
5. Nếu VPS ở VN có băng thông giới hạn thì tính traffic game (nhỏ) nên thường đủ.

## 9. Checklist kiểm tra

```bash
printf '<policy-file-request/>\0' | nc -w3 tcp.ttuanthanh.tech 843     # phải ra <cross-domain-policy>
printf '<policy-file-request/>\0' | nc -w3 tcp.ttuanthanh.tech 41843
nc -vz tcp.ttuanthanh.tech 49119
curl -I https://bangbang.ttuanthanh.tech/admin/buff                    # 403 (WAF)
curl -I https://bangbang.ttuanthanh.tech/metrics                       # 403
curl https://bangbang.ttuanthanh.tech/rez/server.cub                   # serverIp=tcp.ttuanthanh.tech, port=49119
```

Chưa kiểm chứng: Flash client chấp nhận hostname trong `<serverIp>`. Nếu không kết nối được, đặt `BB_ADVERTISE_HOST=<IP gateway>`.
