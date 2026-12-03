#!/usr/bin/env python3
"""
Antigravity CLI (agy) Multi-Account Quota Tracker (Ubuntu / Linux)
------------------------------------------------------------------
Theo dõi và cập nhật quota còn lại cho NHIỀU tài khoản Google AI Pro trong
1 lần chạy duy nhất trên Ubuntu/Linux bằng cách tách riêng thư mục HOME và
cô lập D-Bus cho từng tài khoản (không đụng tới keyring hay phiên `agy` chính).

Cơ chế hoạt động:
- Mỗi tài khoản được lưu trong một thư mục profile độc lập:
      ~/.agy_quota_tracker/profiles/<tên_tài_khoản>/
- Khi chạy `login <tên>` hoặc `update-all`, script đặt biến môi trường `HOME`
  trỏ vào thư mục profile đó và gỡ `DBUS_SESSION_BUS_ADDRESS` để `agy` lưu/đọc
  OAuth token trực tiếp dưới dạng file trong `.gemini/antigravity-cli/` thay vì
  dùng chung Secret Service (keyring) toàn máy.
- Kiểm tra quota bằng lệnh chỉ-đọc chính thức (không tốn token):
      agy -p /usage --output-format json --print-timeout 25s

Yêu cầu: Python 3.9+ (chỉ dùng thư viện chuẩn, không cần cài thêm package).

Quy trình sử dụng nhanh trên Ubuntu:
    # 1. Đăng nhập 1 lần cho từng tài khoản (mỗi tài khoản 1 tên riêng):
    python3 agy_quota_tracker.py login pro-1
    python3 agy_quota_tracker.py login pro-2
    python3 agy_quota_tracker.py login pro-3

    # 2. Quét & cập nhật quota TẤT CẢ tài khoản trong 1 lệnh duy nhất:
    python3 agy_quota_tracker.py update-all

    # 3. Xem bảng tổng hợp (không gọi mạng, tự tính đếm ngược giờ reset):
    python3 agy_quota_tracker.py status

    # 4. Theo dõi tự động tất cả tài khoản mỗi 5 phút:
    python3 agy_quota_tracker.py watch-all --interval 300
"""

from __future__ import annotations

import argparse
import concurrent.futures
import json
import os
import re
import shutil
import subprocess
import sys
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any

DEFAULT_ROOT_DIR = Path.home() / ".agy_quota_tracker"
DEFAULT_TIMEOUT_SEC = 25
DEFAULT_WORKERS = 3

# Biểu thức chính quy phân tích đầu ra của `agy -p /usage` và `agy -p /credits`
PERCENT_RE = re.compile(r"(\d{1,3})\s*%")
ISO_TS_RE = re.compile(
    r"\b(\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\b"
)
REL_RESET_RE = re.compile(
    r"(?:resets?|refresh(?:es)?)\s+in\s+([^\n,)\]]+)", re.IGNORECASE
)
CREDITS_RE = re.compile(
    r"(?:AI\s*Credits?|Credits?)\s*[:\-]?\s*(\d+(?:\.\d+)?)", re.IGNORECASE
)
SAFE_ACCOUNT_RE = re.compile(r"^[A-Za-z0-9._@-]+$")


def utc_now() -> datetime:
    return datetime.now(timezone.utc)


def validate_account_name(name: str) -> str:
    cleaned = name.strip()
    if not cleaned or not SAFE_ACCOUNT_RE.match(cleaned) or cleaned in (".", ".."):
        raise RuntimeError(
            f"Tên tài khoản '{name}' không hợp lệ. Chỉ dùng chữ, số, '.', '_', '-', '@'."
        )
    return cleaned


def get_paths(root_dir: Path) -> tuple[Path, Path]:
    root = root_dir.expanduser()
    profiles_dir = root / "profiles"
    state_file = root / "state.json"
    return profiles_dir, state_file


def get_profile_dir(root_dir: Path, account: str) -> Path:
    profiles_dir, _ = get_paths(root_dir)
    return profiles_dir / validate_account_name(account)


def build_isolated_env(profile_dir: Path, keep_display: bool = False) -> dict[str, str]:
    """
    Tạo môi trường cô lập cho 1 tài khoản trên Ubuntu/Linux:
    - Tách HOME và XDG_* vào thư mục profile riêng.
    - Gỡ DBUS_SESSION_BUS_ADDRESS & GNOME_KEYRING_CONTROL để `agy` không đọc/ghi
      đè keyring toàn máy mà dùng file token cục bộ trong profile.
    """
    env = os.environ.copy()
    env["HOME"] = str(profile_dir)
    env["XDG_CONFIG_HOME"] = str(profile_dir / ".config")
    env["XDG_DATA_HOME"] = str(profile_dir / ".local" / "share")
    env["XDG_CACHE_HOME"] = str(profile_dir / ".cache")
    env["NO_COLOR"] = "1"

    for key in (
        "DBUS_SESSION_BUS_ADDRESS",
        "GNOME_KEYRING_CONTROL",
        "GNOME_KEYRING_PID",
    ):
        env.pop(key, None)

    if not keep_display:
        # Chế độ quét ngầm: tránh `agy` tự bật trình duyệt nếu token hết hạn
        env.pop("DISPLAY", None)
        env.pop("WAYLAND_DISPLAY", None)
        env["BROWSER"] = "false"

    return env


def ensure_profile_dirs(profile_dir: Path) -> None:
    for sub in (
        profile_dir,
        profile_dir / ".config",
        profile_dir / ".local" / "share",
        profile_dir / ".cache",
        profile_dir / ".gemini" / "antigravity-cli",
    ):
        sub.mkdir(parents=True, exist_ok=True)
    os.chmod(profile_dir, 0o700)


def profile_has_token(profile_dir: Path) -> bool:
    cli_dir = profile_dir / ".gemini" / "antigravity-cli"
    if not cli_dir.exists():
        return False
    for p in cli_dir.rglob("*"):
        if p.is_file() and ("token" in p.name.lower() or "oauth" in p.name.lower() or "cred" in p.name.lower()):
            return True
    return False


def parse_iso_timestamp(ts: str | None) -> datetime | None:
    if not ts:
        return None
    cleaned = ts.strip().replace(" ", "T")
    if cleaned.endswith("Z"):
        cleaned = cleaned[:-1] + "+00:00"
    try:
        dt = datetime.fromisoformat(cleaned)
        if dt.tzinfo is None:
            dt = dt.replace(tzinfo=timezone.utc)
        return dt.astimezone(timezone.utc)
    except ValueError:
        return None


def format_countdown(reset_iso: str | None, reset_text: str | None = None) -> str:
    dt = parse_iso_timestamp(reset_iso)
    if dt is None:
        return reset_text or "-"
    delta_sec = int((dt - utc_now()).total_seconds())
    if delta_sec <= 0:
        return "Đã reset"
    days, rem = divmod(delta_sec, 86400)
    hours, rem = divmod(rem, 3600)
    minutes = rem // 60
    parts: list[str] = []
    if days:
        parts.append(f"{days}d")
    if hours or days:
        parts.append(f"{hours}h")
    parts.append(f"{minutes}m")
    return "còn " + " ".join(parts)


def format_age(updated_iso: str | None) -> str:
    dt = parse_iso_timestamp(updated_iso)
    if dt is None:
        return "-"
    delta_sec = max(0, int((utc_now() - dt).total_seconds()))
    if delta_sec < 60:
        return f"{delta_sec}s trước"
    minutes = delta_sec // 60
    if minutes < 60:
        return f"{minutes}m trước"
    hours, mins = divmod(minutes, 60)
    if hours < 24:
        return f"{hours}h {mins}m trước"
    days = hours // 24
    return f"{days}d trước"


def normalize_group_name(raw_group: str) -> str:
    """Chuẩn hóa tên nhóm model, giữ tách biệt Gemini 4 Argon (riêng trên gói Pro)."""
    text = raw_group.strip()
    low = text.lower()
    if "argon" in low:
        return "Gemini 4 Argon"
    if "claude" in low or "gpt" in low:
        return "Claude & GPT"
    if "gemini" in low:
        return "Gemini Models"
    return text or "Unknown"


def detect_window_type(text: str) -> str | None:
    low = text.lower()
    if any(k in low for k in ("five hour", "5-hour", "5 hour", "5h", "session", "short")):
        return "five_hour"
    if any(k in low for k in ("weekly", "week", "7-day", "7 day")):
        return "weekly"
    return None


def parse_usage_text(raw_text: str) -> list[dict[str, Any]]:
    """
    Phân tích nội dung text trả về từ `agy -p /usage`.
    Hỗ trợ cả dạng bảng phân cách bằng `|` / nhiều khoảng trắng và dạng nhiều dòng.
    """
    entries: list[dict[str, Any]] = []
    current_group: str | None = None

    for raw_line in raw_text.splitlines():
        line = raw_line.strip()
        if not line or set(line) <= set("-=|+─━┌┐└┘├┤┬┴┼ "):
            continue

        low_line = line.lower()
        pct_match = PERCENT_RE.search(line)

        if not pct_match:
            if ("model" in low_line and "limit" in low_line) or (
                "remaining" in low_line and "reset" in low_line
            ):
                continue
            if any(k in low_line for k in ("gemini", "claude", "gpt", "argon")):
                current_group = normalize_group_name(line.rstrip(":"))
            continue

        if "|" in line:
            cols = [c.strip() for c in line.strip("|").split("|") if c.strip()]
        else:
            cols = [c.strip() for c in re.split(r"\s{2,}", line) if c.strip()]

        pct_val = int(pct_match.group(1))
        iso_match = ISO_TS_RE.search(line)
        rel_match = REL_RESET_RE.search(line)
        reset_iso = iso_match.group(1) if iso_match else None
        reset_text = rel_match.group(1).strip() if rel_match else None

        group_name = current_group
        window_type = detect_window_type(line)

        if len(cols) >= 3:
            if any(k in cols[0].lower() for k in ("gemini", "claude", "gpt", "argon")):
                group_name = normalize_group_name(cols[0])
                current_group = group_name
            if window_type is None:
                window_type = detect_window_type(cols[1])
        else:
            if any(k in low_line for k in ("gemini", "claude", "gpt", "argon")):
                prefix = re.split(r"[:\-–—]", line, maxsplit=1)[0]
                if any(k in prefix.lower() for k in ("gemini", "claude", "gpt", "argon")):
                    group_name = normalize_group_name(prefix)
                    current_group = group_name

        entries.append(
            {
                "group": group_name or "General",
                "window": window_type or "unknown",
                "remaining_pct": pct_val,
                "reset_at": reset_iso,
                "reset_text": reset_text,
            }
        )

    return entries


def extract_response_text(stdout: str) -> tuple[str, dict[str, Any] | None]:
    """Trích trường `response` từ JSON envelope của `agy -p ... --output-format json`."""
    text = stdout.strip()
    if not text:
        return "", None
    try:
        payload = json.loads(text)
        if isinstance(payload, dict):
            if payload.get("status") == "ERROR":
                err = payload.get("error") or "Antigravity CLI trả về trạng thái ERROR."
                raise RuntimeError(err)
            return str(payload.get("response", "")), payload
    except json.JSONDecodeError:
        pass
    return text, None


def run_agy_command(
    agy_bin: str,
    slash_cmd: str,
    timeout_sec: int,
    profile_dir: Path | None = None,
) -> str:
    """Chạy lệnh slash chỉ-đọc ở chế độ headless (không tốn token)."""
    cmd = [
        agy_bin,
        "-p",
        slash_cmd,
        "--output-format",
        "json",
        "--print-timeout",
        f"{timeout_sec}s",
    ]
    if profile_dir is not None:
        env = build_isolated_env(profile_dir, keep_display=False)
    else:
        env = os.environ.copy()
        env.setdefault("NO_COLOR", "1")

    try:
        proc = subprocess.run(
            cmd,
            capture_output=True,
            text=True,
            timeout=timeout_sec + 5,
            env=env,
        )
    except FileNotFoundError as exc:
        raise RuntimeError(
            f"Không tìm thấy lệnh '{agy_bin}'. Kiểm tra Antigravity CLI đã cài và nằm trong PATH."
        ) from exc
    except subprocess.TimeoutExpired as exc:
        raise RuntimeError(
            f"Timeout sau {timeout_sec}s (có thể phiên đăng nhập đã hết hạn — hãy chạy lại `login`)."
        ) from exc

    if proc.returncode != 0:
        err_msg = (proc.stderr or proc.stdout).strip()
        raise RuntimeError(
            f"exit={proc.returncode}: {err_msg or 'Chưa đăng nhập hoặc lỗi kết nối.'}"
        )

    response_text, _ = extract_response_text(proc.stdout)
    return response_text


def load_state(state_file: Path) -> dict[str, Any]:
    if not state_file.exists():
        return {"schema_version": 2, "accounts": {}}
    try:
        return json.loads(state_file.read_text(encoding="utf-8"))
    except (json.JSONDecodeError, OSError) as exc:
        raise RuntimeError(f"Không đọc được file trạng thái {state_file}: {exc}") from exc


def save_state(state_file: Path, data: dict[str, Any]) -> None:
    state_file.parent.mkdir(parents=True, exist_ok=True)
    tmp_file = state_file.with_suffix(".tmp")
    tmp_file.write_text(
        json.dumps(data, indent=2, ensure_ascii=False) + "\n", encoding="utf-8"
    )
    os.chmod(tmp_file, 0o600)
    tmp_file.replace(state_file)


def fetch_account_record(
    account: str,
    agy_bin: str,
    timeout_sec: int,
    profile_dir: Path | None,
    with_credits: bool = False,
) -> dict[str, Any]:
    """Lấy snapshot quota cho 1 tài khoản (an toàn để chạy song song)."""
    try:
        raw_usage = run_agy_command(agy_bin, "/usage", timeout_sec, profile_dir=profile_dir)
        parsed_quotas = parse_usage_text(raw_usage)

        ai_credits: float | int | None = None
        raw_credits: str | None = None
        if with_credits:
            try:
                raw_credits = run_agy_command(
                    agy_bin, "/credits", timeout_sec, profile_dir=profile_dir
                )
                m = CREDITS_RE.search(raw_credits)
                if m:
                    num = float(m.group(1))
                    ai_credits = int(num) if num.is_integer() else num
            except RuntimeError:
                pass

        record: dict[str, Any] = {
            "updated_at": utc_now().isoformat(),
            "status": "ok",
            "error": None,
            "quotas": parsed_quotas,
            "ai_credits": ai_credits,
            "raw_usage": raw_usage,
        }
        if raw_credits is not None:
            record["raw_credits"] = raw_credits
        return record
    except RuntimeError as exc:
        return {
            "updated_at": utc_now().isoformat(),
            "status": "error",
            "error": str(exc),
            "quotas": [],
            "ai_credits": None,
        }


def list_configured_profiles(root_dir: Path) -> list[str]:
    profiles_dir, _ = get_paths(root_dir)
    if not profiles_dir.exists():
        return []
    return sorted(p.name for p in profiles_dir.iterdir() if p.is_dir())


def summarize_account_quotas(quotas: list[dict[str, Any]]) -> dict[str, dict[str, Any]]:
    grouped: dict[str, dict[str, Any]] = {}
    for item in quotas:
        grp = item["group"]
        win = item["window"]
        grouped.setdefault(grp, {})[win] = item
    return grouped


def print_status_table(state: dict[str, Any], as_json: bool = False) -> None:
    accounts: dict[str, Any] = state.get("accounts", {})
    if as_json:
        print(json.dumps(state, indent=2, ensure_ascii=False))
        return

    if not accounts:
        print(
            "Chưa có tài khoản nào. Thêm tài khoản bằng:\n"
            "  python3 agy_quota_tracker.py login pro-1"
        )
        return

    rows: list[list[str]] = []
    for name, info in sorted(accounts.items()):
        updated = format_age(info.get("updated_at"))
        credits_val = info.get("ai_credits")
        credits_str = str(credits_val) if credits_val is not None else "-"
        quotas = info.get("quotas") or []
        err = info.get("error")

        if err:
            short_err = err if len(err) <= 45 else err[:42] + "..."
            rows.append([name, f"[LỖI] {short_err}", "-", "-", credits_str, updated])
            continue

        if not quotas:
            rows.append([name, "(chưa tách được bảng)", "-", "-", credits_str, updated])
            continue

        grouped = summarize_account_quotas(quotas)
        first = True
        for grp, windows in grouped.items():
            h5 = windows.get("five_hour")
            wk = windows.get("weekly")
            h5_str = f"{h5['remaining_pct']}%" if h5 else "-"
            h5_rst = format_countdown(h5.get("reset_at"), h5.get("reset_text")) if h5 else "-"
            wk_str = f"{wk['remaining_pct']}%" if wk else "-"
            wk_rst = format_countdown(wk.get("reset_at"), wk.get("reset_text")) if wk else "-"
            rows.append(
                [
                    name if first else "",
                    grp,
                    f"{h5_str} ({h5_rst})" if h5 else "-",
                    f"{wk_str} ({wk_rst})" if wk else "-",
                    credits_str if first else "",
                    updated if first else "",
                ]
            )
            first = False

    headers = ["Tài khoản", "Nhóm Model", "Hạn mức 5 giờ", "Hạn mức tuần", "AI Credits", "Cập nhật"]
    col_widths = [
        max(len(headers[i]), *(len(r[i]) for r in rows)) for i in range(len(headers))
    ]

    def fmt_row(vals: list[str]) -> str:
        return " | ".join(vals[i].ljust(col_widths[i]) for i in range(len(headers)))

    print(fmt_row(headers))
    print("-+-".join("-" * w for w in col_widths))
    for r in rows:
        print(fmt_row(r))


def cmd_login(args: argparse.Namespace) -> int:
    account = validate_account_name(args.account)
    root_dir = Path(args.root_dir).expanduser()
    profile_dir = get_profile_dir(root_dir, account)
    ensure_profile_dirs(profile_dir)

    agy_bin = args.agy_bin or shutil.which("agy") or "agy"
    env = build_isolated_env(profile_dir, keep_display=True)

    print(
        f"=== Đăng nhập profile cô lập cho '{account}' ===\n"
        f"Thư mục profile: {profile_dir}\n"
        "Hướng dẫn:\n"
        "  1. Hoàn tất đăng nhập Google trong phiên `agy` sắp mở (mở link OAuth trên trình duyệt nếu được in ra).\n"
        "  2. Sau khi vào được dấu nhắc `agy`, thoát ra bằng `/exit` hoặc Ctrl+C.\n"
        "  3. Script sẽ tự động lưu profile và quét thử quota lần đầu.\n"
    )

    try:
        subprocess.run([agy_bin], env=env, check=False)
    except FileNotFoundError:
        print(f"Lỗi: Không tìm thấy lệnh '{agy_bin}' trong PATH.", file=sys.stderr)
        return 1

    if not profile_has_token(profile_dir):
        print(
            f"[Cảnh báo] Chưa thấy file token trong {profile_dir / '.gemini' / 'antigravity-cli'}.\n"
            "Nếu bạn chưa hoàn tất đăng nhập, hãy chạy lại lệnh `login`.",
            file=sys.stderr,
        )

    print(f"\nĐang kiểm tra quota lần đầu cho '{account}'...")
    _, state_file = get_paths(root_dir)
    state = load_state(state_file)
    record = fetch_account_record(
        account, agy_bin, args.timeout, profile_dir=profile_dir, with_credits=args.with_credits
    )
    state.setdefault("accounts", {})[account] = record
    save_state(state_file, state)

    if args.raw and record.get("raw_usage"):
        print("--- RAW /usage ---")
        print(record["raw_usage"])
        print("------------------")

    print_status_table(state, as_json=args.json)
    return 0 if record["status"] == "ok" else 1


def cmd_update(args: argparse.Namespace) -> int:
    account = validate_account_name(args.account)
    root_dir = Path(args.root_dir).expanduser()
    profile_dir = get_profile_dir(root_dir, account)
    use_profile: Path | None = profile_dir if profile_dir.exists() else None

    if use_profile is None:
        print(
            f"[Lưu ý] Chưa có profile cô lập cho '{account}', đang đọc từ phiên `agy` mặc định.\n"
            f"Để track nhiều tài khoản trong 1 lần, hãy chạy: python3 {Path(__file__).name} login {account}",
            file=sys.stderr,
        )

    agy_bin = args.agy_bin or shutil.which("agy") or "agy"
    _, state_file = get_paths(root_dir)
    state = load_state(state_file)

    record = fetch_account_record(
        account, agy_bin, args.timeout, profile_dir=use_profile, with_credits=args.with_credits
    )
    state.setdefault("accounts", {})[account] = record
    save_state(state_file, state)

    if args.raw and record.get("raw_usage"):
        print("--- RAW /usage ---")
        print(record["raw_usage"])
        print("------------------")

    print_status_table(state, as_json=args.json)
    return 0 if record["status"] == "ok" else 1


def cmd_update_all(args: argparse.Namespace) -> int:
    root_dir = Path(args.root_dir).expanduser()
    profiles = list_configured_profiles(root_dir)
    if not profiles:
        print(
            "Chưa có profile nào được lưu. Hãy thêm ít nhất 1 tài khoản bằng:\n"
            f"  python3 {Path(__file__).name} login pro-1",
            file=sys.stderr,
        )
        return 1

    agy_bin = args.agy_bin or shutil.which("agy") or "agy"
    _, state_file = get_paths(root_dir)
    state = load_state(state_file)
    workers = max(1, min(args.workers, len(profiles)))

    if not args.json:
        print(f"Đang quét {len(profiles)} tài khoản ({workers} luồng song song)...")

    def _task(acc: str) -> tuple[str, dict[str, Any]]:
        pdir = get_profile_dir(root_dir, acc)
        return acc, fetch_account_record(
            acc, agy_bin, args.timeout, profile_dir=pdir, with_credits=args.with_credits
        )

    errors = 0
    with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
        for acc, record in pool.map(_task, profiles):
            if record["status"] != "ok":
                errors += 1
                # Giữ lại quota cũ nếu lần quét mới lỗi nhưng vẫn ghi nhận thông báo lỗi
                prev = state.get("accounts", {}).get(acc, {})
                if prev.get("quotas"):
                    record["last_known_quotas"] = prev["quotas"]
            state.setdefault("accounts", {})[acc] = record

    save_state(state_file, state)
    print_status_table(state, as_json=args.json)
    return 0 if errors == 0 else 1


def cmd_watch_all(args: argparse.Namespace) -> int:
    print(
        f"Đang tự động quét tất cả tài khoản mỗi {args.interval}s (nhấn Ctrl+C để dừng)..."
    )
    try:
        while True:
            print(f"\n[{datetime.now().strftime('%H:%M:%S')}] Cập nhật toàn bộ tài khoản:")
            cmd_update_all(args)
            time.sleep(args.interval)
    except KeyboardInterrupt:
        print("\nĐã dừng theo dõi.")
        return 0


def cmd_list(args: argparse.Namespace) -> int:
    root_dir = Path(args.root_dir).expanduser()
    profiles = list_configured_profiles(root_dir)
    if not profiles:
        print("Chưa có profile nào. Chạy `login <tên>` để thêm tài khoản.")
        return 0
    print(f"Danh sách profile trong {root_dir / 'profiles'}:")
    for acc in profiles:
        pdir = get_profile_dir(root_dir, acc)
        token_flag = "có token" if profile_has_token(pdir) else "chưa thấy file token"
        print(f"  - {acc} ({token_flag})")
    return 0


def cmd_status(args: argparse.Namespace) -> int:
    root_dir = Path(args.root_dir).expanduser()
    _, state_file = get_paths(root_dir)
    state = load_state(state_file)
    print_status_table(state, as_json=args.json)
    return 0


def cmd_remove(args: argparse.Namespace) -> int:
    account = validate_account_name(args.account)
    root_dir = Path(args.root_dir).expanduser()
    profile_dir = get_profile_dir(root_dir, account)
    _, state_file = get_paths(root_dir)

    removed_any = False
    state = load_state(state_file)
    if account in state.get("accounts", {}):
        del state["accounts"][account]
        save_state(state_file, state)
        removed_any = True

    if profile_dir.exists() and not args.keep_profile:
        shutil.rmtree(profile_dir)
        removed_any = True

    if not removed_any:
        print(f"Không tìm thấy tài khoản '{account}'.", file=sys.stderr)
        return 1

    print(f"Đã xóa tài khoản '{account}'.")
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Theo dõi và cập nhật quota còn lại cho nhiều tài khoản Google AI Pro trên Ubuntu/Linux (Antigravity CLI)."
    )
    parser.add_argument(
        "--root-dir",
        default=str(DEFAULT_ROOT_DIR),
        help=f"Thư mục lưu profiles và state.json (mặc định: {DEFAULT_ROOT_DIR})",
    )
    parser.add_argument(
        "--agy-bin",
        default=None,
        help="Đường dẫn tới binary `agy` nếu không nằm trong PATH.",
    )
    parser.add_argument(
        "--timeout",
        type=int,
        default=DEFAULT_TIMEOUT_SEC,
        help=f"Timeout cho mỗi lệnh `agy` theo giây (mặc định: {DEFAULT_TIMEOUT_SEC}).",
    )

    sub = parser.add_subparsers(dest="command", required=True)

    p_login = sub.add_parser("login", help="Đăng nhập 1 lần để tạo profile cô lập cho tài khoản.")
    p_login.add_argument("account", help="Tên gợi nhớ (vd: pro-1, acc-work).")
    p_login.add_argument("--with-credits", action="store_true", help="Lấy thêm số dư AI Credits.")
    p_login.add_argument("--raw", action="store_true", help="In thêm nội dung thô từ `agy -p /usage`.")
    p_login.add_argument("--json", action="store_true", help="Xuất kết quả dạng JSON.")
    p_login.set_defaults(func=cmd_login)

    p_all = sub.add_parser("update-all", help="Quét và cập nhật quota TẤT CẢ tài khoản trong 1 lần.")
    p_all.add_argument("--workers", type=int, default=DEFAULT_WORKERS, help=f"Số luồng quét song song (mặc định: {DEFAULT_WORKERS}).")
    p_all.add_argument("--with-credits", action="store_true", help="Lấy thêm số dư AI Credits.")
    p_all.add_argument("--json", action="store_true", help="Xuất kết quả dạng JSON.")
    p_all.set_defaults(func=cmd_update_all)

    p_wall = sub.add_parser("watch-all", help="Tự động quét toàn bộ tài khoản định kỳ.")
    p_wall.add_argument("--interval", type=int, default=300, help="Chu kỳ quét theo giây (mặc định: 300s).")
    p_wall.add_argument("--workers", type=int, default=DEFAULT_WORKERS, help=f"Số luồng quét song song (mặc định: {DEFAULT_WORKERS}).")
    p_wall.add_argument("--with-credits", action="store_true", help="Lấy thêm số dư AI Credits.")
    p_wall.add_argument("--json", action="store_true", help="Xuất kết quả dạng JSON.")
    p_wall.set_defaults(func=cmd_watch_all)

    p_upd = sub.add_parser("update", help="Cập nhật quota cho riêng 1 tài khoản.")
    p_upd.add_argument("account", help="Tên tài khoản.")
    p_upd.add_argument("--with-credits", action="store_true", help="Lấy thêm số dư AI Credits.")
    p_upd.add_argument("--raw", action="store_true", help="In thêm nội dung thô từ `agy -p /usage`.")
    p_upd.add_argument("--json", action="store_true", help="Xuất kết quả dạng JSON.")
    p_upd.set_defaults(func=cmd_update)

    p_st = sub.add_parser("status", help="Xem bảng tổng hợp quota đã lưu (không gọi mạng).")
    p_st.add_argument("--json", action="store_true", help="Xuất kết quả dạng JSON.")
    p_st.set_defaults(func=cmd_status)

    p_ls = sub.add_parser("list", help="Liệt kê các profile đã tạo.")
    p_ls.set_defaults(func=cmd_list)

    p_rm = sub.add_parser("remove", help="Xóa một tài khoản và thư mục profile của nó.")
    p_rm.add_argument("account", help="Tên tài khoản cần xóa.")
    p_rm.add_argument("--keep-profile", action="store_true", help="Chỉ xóa khỏi bảng, giữ lại thư mục profile.")
    p_rm.set_defaults(func=cmd_remove)

    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    try:
        return args.func(args)
    except RuntimeError as exc:
        print(f"Lỗi: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
