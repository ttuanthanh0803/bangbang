#!/usr/bin/env python3
import http.cookiejar
import json
import socket
import struct
import time
import urllib.error
import urllib.request

BASE_HTTP = "http://127.0.0.1:19083"
TCP_HOST = "127.0.0.1"
TCP_PORT = 49119

def pstr(s: str) -> bytes:
    b = s.encode("utf-8")
    return struct.pack("<H", len(b)) + b

def read_pstr(buf: bytes, off: int):
    (n,) = struct.unpack_from("<H", buf, off)
    off += 2
    return buf[off:off+n].decode("utf-8", errors="replace"), off + n

def encode_frame(msg_id: int, payload: bytes = b"") -> bytes:
    return struct.pack("<HHI", 8 + len(payload), msg_id, 0) + payload

class TcpClient:
    def __init__(self, host, port):
        self.sock = socket.create_connection((host, port), timeout=5.0)
        self.buf = b""
        hs = b""
        while len(hs) < 2:
            c = self.sock.recv(2 - len(hs))
            if not c:
                raise EOFError("closed during handshake")
            hs += c

    def send(self, msg_id: int, payload: bytes = b""):
        self.sock.sendall(encode_frame(msg_id, payload))

    def recv_frame(self, timeout=5.0):
        self.sock.settimeout(timeout)
        while True:
            if len(self.buf) >= 8:
                total, msg_id, res = struct.unpack_from("<HHI", self.buf, 0)
                if len(self.buf) >= total:
                    payload = self.buf[8:total]
                    self.buf = self.buf[total:]
                    return msg_id, payload
            chunk = self.sock.recv(65536)
            if not chunk:
                raise EOFError("socket closed")
            self.buf += chunk

    def recv_until(self, target_id: int, timeout=5.0):
        frames = []
        deadline = time.time() + timeout
        try:
            while time.time() < deadline:
                mid, payload = self.recv_frame(timeout=max(0.1, deadline - time.time()))
                frames.append((mid, payload))
                if mid == target_id:
                    return frames
        except TimeoutError:
            pass
        raise TimeoutError(f"Timed out waiting for {target_id}, got {[m for m,_ in frames]}: {[p[:40] for _,p in frames]}")

    def close(self):
        self.sock.close()

def http_post(opener, path, data):
    req = urllib.request.Request(
        BASE_HTTP + path,
        data=json.dumps(data).encode("utf-8"),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    try:
        with opener.open(req, timeout=5) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        return json.loads(e.read().decode("utf-8"))

def connect_gate(tag):
    cj = http.cookiejar.CookieJar()
    opener = urllib.request.HTTPCookieProcessor(cj)
    op = urllib.request.build_opener(opener)
    username = f"repro_{tag}_{int(time.time()*1000)%100000}"
    http_post(op, "/api/register", {"username": username, "password": "password123"})
    s = http_post(op, "/api/session", {})
    token = s["loginToken"]
    c1 = TcpClient(TCP_HOST, TCP_PORT)
    c1.send(52, struct.pack("<III", 0, 0, 0) + pstr("curVersion=1.0.1.8480"))
    c1.recv_until(903)
    c1.send(51, struct.pack("<B", 0) + pstr(username) + pstr(token) + pstr("")*6 + struct.pack("<I", 1))
    frames = c1.recv_until(906)
    game_token = profile_id = 0
    for mid, pl in frames:
        if mid == 901:
            game_token, _, _, profile_id = struct.unpack_from("<4I", pl, 0)
    c1.close()

    c2 = TcpClient(TCP_HOST, TCP_PORT)
    c2.send(52, struct.pack("<III", 0, 0, 0) + pstr("1.0.1.8480"))
    c2.recv_until(903)
    c2.send(54, struct.pack("<II", game_token, profile_id))
    frames = c2.recv_until(1008)
    char_uuid, _ = read_pstr(frames[-1][1], 0)
    c2.send(56, pstr(char_uuid) + pstr("") + struct.pack("<I", profile_id) + pstr("") + struct.pack("<h", 1))
    c2.recv_until(1036)
    c2.send(72, b"")
    c2.recv_until(1150)
    c2.send(165, b"")
    c2.send(61, b"")
    c2.recv_until(1003)
    return c2, profile_id

def test_pvp_queue():
    print("--- Testing PvP Queue (C610 op=2) ---")
    c2, pid = connect_gate("pvp")
    try:
        c2.send(610, struct.pack("<B", 2))
        frames = c2.recv_until(1721, timeout=15.0)
        print("PvP prebattle pair:", [m for m, _ in frames])
        room_id = struct.unpack_from("<I", frames[-1][1], 0)[0]
        c2.send(614, struct.pack("<I", room_id))
        frames = c2.recv_until(1705, timeout=5.0)
        scene_id = struct.unpack_from("<I", frames[-1][1], 0)[0]
        print("PvP S1705 scene_id:", scene_id)
        c2.send(605, struct.pack("<4I", scene_id, pid, 15, 100))
        c2.send(552, struct.pack("<I", scene_id))
        frames = c2.recv_until(1564, timeout=5.0)
        print("PvP entered battle S1564! frames:", [m for m, _ in frames])
    finally:
        c2.close()

def test_solo_pve():
    print("--- Testing Solo PvE (C600 type=4 map=201) ---")
    c2, pid = connect_gate("pve")
    try:
        c2.send(600, struct.pack("<BBI", 4, 1, 201))
        frames = c2.recv_until(1700, timeout=5.0)
        print("Solo PvE S1700:", [m for m, _ in frames])
        c2.send(602, struct.pack("<BI", 24, pid))
        frames = c2.recv_until(1705, timeout=5.0)
        print("Solo PvE S1705:", [m for m, _ in frames])
        scene_id = struct.unpack_from("<I", frames[-1][1], 0)[0]
        c2.send(605, struct.pack("<4I", scene_id, pid, 15, 100))
        c2.send(552, struct.pack("<I", scene_id))
        frames = c2.recv_until(1564, timeout=5.0)
        print("Solo PvE entered battle S1564! frames:", [m for m, _ in frames])
    finally:
        c2.close()

def test_rank_queue():
    print("--- Testing Rank Queue (C610 op=9) ---")
    c2, pid = connect_gate("rank")
    try:
        c2.send(610, struct.pack("<B", 9))
        frames = c2.recv_until(1721, timeout=15.0)
        print("Rank prebattle pair:", [m for m, _ in frames])
        room_id = struct.unpack_from("<I", frames[-1][1], 0)[0]
        c2.send(614, struct.pack("<I", room_id))
        frames = c2.recv_until(1705, timeout=5.0)
        scene_id = struct.unpack_from("<I", frames[-1][1], 0)[0]
        c2.send(605, struct.pack("<4I", scene_id, pid, 15, 100))
        c2.send(552, struct.pack("<I", scene_id))
        frames = c2.recv_until(1564, timeout=5.0)
        print("Rank entered battle S1564! frames:", [m for m, _ in frames])
    finally:
        c2.close()

def test_team_pve():
    print("--- Testing Team PvE (C600 type=3 map=201) ---")
    c2, pid = connect_gate("tpve")
    try:
        c2.send(600, struct.pack("<BBI", 3, 1, 201))
        frames = c2.recv_until(1700, timeout=5.0)
        print("Team PvE S1700:", [m for m, _ in frames])
        c2.send(602, struct.pack("<BI", 24, pid))
        frames = c2.recv_until(1721, timeout=5.0)
        room_id = struct.unpack_from("<I", frames[-1][1], 0)[0]
        c2.send(614, struct.pack("<I", room_id))
        frames = c2.recv_until(1705, timeout=5.0)
        scene_id = struct.unpack_from("<I", frames[-1][1], 0)[0]
        c2.send(605, struct.pack("<4I", scene_id, pid, 15, 100))
        c2.send(552, struct.pack("<I", scene_id))
        frames = c2.recv_until(1564, timeout=5.0)
        print("Team PvE entered battle S1564! frames:", [m for m, _ in frames])
    finally:
        c2.close()

if __name__ == "__main__":
    for fn in (test_solo_pve, test_team_pve, test_pvp_queue, test_rank_queue):
        try:
            fn()
        except Exception as e:
            print(f"{fn.__name__} err:", e)
