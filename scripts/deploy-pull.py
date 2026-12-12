#!/usr/bin/env python3
"""Real-time Docker Engine API image puller over Unix socket.

Connects directly to /var/run/docker.sock (zero third-party dependencies) to
stream structured NDJSON progress events: real downloaded/total MB, percentage,
smoothed MB/s transfer speed, ETA, and per-layer extracting status.

Detects real download stalls by tracking byte/state deltas (never false-killing
a slow but progressing large layer) and retries only the failed image.
"""

import argparse
import base64
import collections
import concurrent.futures
import http.client
import json
import os
import signal
import socket
import sys
import threading
import time
import urllib.parse


class PullSocket(socket.socket):
    """Keep short polls below socket.makefile(), which cannot recover from a timeout."""

    def __init__(self, poll_timeout):
        super().__init__(socket.AF_UNIX, socket.SOCK_STREAM)
        self.poll_timeout = poll_timeout

    def recv_into(self, *args, **kwargs):
        while True:
            self.settimeout(self.poll_timeout())
            try:
                return super().recv_into(*args, **kwargs)
            except TimeoutError:
                continue


class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, socket_path, timeout=30.0, *, poll_timeout=None):
        super().__init__("localhost", timeout=timeout)
        self._socket_path = socket_path
        self._poll_timeout = poll_timeout

    def connect(self):
        if self._poll_timeout is None:
            sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        else:
            sock = PullSocket(self._poll_timeout)
        sock.settimeout(self.timeout)
        sock.connect(self._socket_path)
        self.sock = sock


def short_name(ref):
    display = ref
    if display.startswith("docker.io/library/"):
        display = display[len("docker.io/library/"):]
    elif display.startswith("docker.io/"):
        display = display[len("docker.io/"):]
    if "@sha256:" in display:
        name, digest = display.split("@sha256:", 1)
        return f"{name.rsplit('/', 1)[-1]}@{digest[:10]}"
    return display.rsplit("/", 1)[-1]


def split_image_ref(ref):
    if "@" in ref:
        return ref, ""
    slash = ref.rfind("/")
    colon = ref.rfind(":")
    if colon > slash:
        return ref[:colon], ref[colon + 1:]
    return ref, "latest"


def format_bytes(num):
    if num < 1024:
        return f"{int(num)}B"
    if num < 1024 ** 2:
        return f"{num / 1024:.0f}KB"
    if num < 1024 ** 3:
        return f"{num / (1024 ** 2):.1f}MB"
    return f"{num / (1024 ** 3):.2f}GB"


def format_eta(seconds):
    if seconds is None or seconds < 0 or seconds > 86400:
        return "--"
    sec = int(seconds)
    if sec < 60:
        return f"{sec}s"
    return f"{sec // 60}m{sec % 60:02d}s"


def load_registry_auth(ref):
    config_dir = os.environ.get("DOCKER_CONFIG") or os.path.expanduser("~/.docker")
    config_path = os.path.join(config_dir, "config.json")
    try:
        with open(config_path, encoding="utf-8") as fp:
            auths = json.load(fp).get("auths") or {}
    except OSError:
        return None
    except ValueError:
        return None
    first = ref.split("/", 1)[0] if "/" in ref else ""
    host = first if ("." in first or ":" in first or first == "localhost") else "https://index.docker.io/v1/"
    candidates = [host, f"https://{host}", f"https://{host}/v1/"]
    if host in ("docker.io", "registry-1.docker.io", "index.docker.io", "https://index.docker.io/v1/"):
        candidates.append("https://index.docker.io/v1/")
    for key in candidates:
        entry = auths.get(key)
        if isinstance(entry, dict) and entry.get("auth"):
            try:
                decoded = base64.b64decode(entry["auth"]).decode("utf-8")
                user, _, pwd = decoded.partition(":")
                payload = json.dumps({"username": user, "password": pwd, "serveraddress": key}).encode("utf-8")
                return base64.b64encode(payload).decode("ascii")
            except Exception:
                continue
    return None


def image_cached(socket_path, ref):
    conn = UnixHTTPConnection(socket_path, timeout=10.0)
    try:
        encoded = urllib.parse.quote(ref, safe="")
        conn.request("GET", f"/images/{encoded}/json")
        resp = conn.getresponse()
        resp.read()
        return resp.status == 200
    except Exception:
        return False
    finally:
        conn.close()


class PullSupervisor:
    def __init__(self, *, socket_path, images, label, mode, width, concurrency, attempts, idle_timeout, retry_delay, log_path, platform=""):
        self.socket_path = socket_path
        self.images = images
        self.label = label
        self.mode = mode
        self.width = max(40, width)
        self.concurrency = max(1, min(concurrency, max(1, len(images))))
        self.attempts = max(1, attempts)
        self.idle_timeout = max(0, idle_timeout)
        self.retry_delay = max(0.0, retry_delay)
        self.log_path = log_path
        self.platform = platform or ""
        self.stop_event = threading.Event()
        self.lock = threading.RLock()
        self.completed = 0
        self.rendered_lines = 0
        self.started_all = time.monotonic()
        self.states = {
            ref: {
                "idx": idx + 1,
                "name": short_name(ref),
                "phase": "pending",
                "layers": {},
                "samples": collections.deque(maxlen=20),
                "started": 0.0,
                "attempt": 0,
                "error": "",
            }
            for idx, ref in enumerate(images)
        }
        self._log_fp = open(log_path, "a", encoding="utf-8") if log_path else None

    def close(self):
        if self._log_fp:
            self._log_fp.close()
            self._log_fp = None

    def log(self, message):
        if not self._log_fp:
            return
        stamp = time.strftime("%H:%M:%S")
        with self.lock:
            self._log_fp.write(f"[{stamp}] {message}\n")
            self._log_fp.flush()

    def _calc_stats(self, st):
        dl_cur = dl_tot = ex_cur = ex_tot = done_layers = active_dl = active_ex = 0
        for layer in st["layers"].values():
            status = layer["status"]
            dl_tot += layer["dl_tot"]
            if status in ("Download complete", "Extracting", "Pull complete", "Already exists"):
                dl_cur += max(layer["dl_cur"], layer["dl_tot"])
            else:
                dl_cur += layer["dl_cur"]
            if status == "Downloading":
                active_dl += 1
            elif status == "Extracting":
                active_ex += 1
                ex_cur += layer["ex_cur"]
                ex_tot += layer["ex_tot"]
            elif status in ("Pull complete", "Already exists"):
                done_layers += 1
        speed = 0.0
        samples = st["samples"]
        if len(samples) >= 2:
            dt = samples[-1][0] - samples[0][0]
            if dt > 0.15:
                speed = max(0.0, (samples[-1][1] - samples[0][1]) / dt)
        eta = (dl_tot - dl_cur) / speed if speed > 1024 and dl_tot > dl_cur else None
        return dl_cur, dl_tot, ex_cur, ex_tot, done_layers, len(st["layers"]), active_dl, active_ex, speed, eta

    def _clear_tty_locked(self):
        if self.mode == "tty" and self.rendered_lines > 0:
            if self.rendered_lines > 1:
                sys.stderr.write(f"\r\033[{self.rendered_lines - 1}A")
            else:
                sys.stderr.write("\r")
            for idx in range(self.rendered_lines):
                sys.stderr.write("\033[2K" + ("\n" if idx < self.rendered_lines - 1 else ""))
            if self.rendered_lines > 1:
                sys.stderr.write(f"\033[{self.rendered_lines - 1}A\r")
            self.rendered_lines = 0

    def emit_line(self, line):
        with self.lock:
            self._clear_tty_locked()
            sys.stderr.write(line + "\n")
            sys.stderr.flush()

    def render_tty(self):
        if self.mode != "tty":
            return
        with self.lock:
            active = [st for st in self.states.values() if st["phase"] in ("pulling", "retrying")]
            elapsed = int(time.monotonic() - self.started_all)
            total_speed = 0.0
            rows = []
            for st in active:
                dl_cur, dl_tot, ex_cur, ex_tot, done_l, tot_l, a_dl, a_ex, spd, eta = self._calc_stats(st)
                total_speed += spd
                if st["phase"] == "retrying":
                    detail = f"retrying ({st['attempt']}/{self.attempts})..."
                elif a_dl > 0 or (dl_tot > 0 and dl_cur < dl_tot):
                    pct = (dl_cur * 100.0 / dl_tot) if dl_tot > 0 else 0.0
                    bar_w = 14
                    filled = min(bar_w, int(pct * bar_w / 100.0))
                    bar = "#" * filled + "-" * (bar_w - filled)
                    detail = f"[{bar}] {pct:5.1f}% {format_bytes(dl_cur)}/{format_bytes(dl_tot)} {format_bytes(spd)}/s ETA {format_eta(eta)}"
                elif a_ex > 0 and ex_tot > 0:
                    pct = ex_cur * 100.0 / ex_tot
                    detail = f"Extracting {pct:5.1f}% {format_bytes(ex_cur)}/{format_bytes(ex_tot)} ({done_l}/{tot_l} layers)"
                elif tot_l > 0:
                    detail = f"Verifying/Extracting ({done_l}/{tot_l} layers)"
                else:
                    detail = "Connecting to registry..."
                rows.append(f"  > {st['name'][:26]:26s} {detail}")
            header = f"{self.label} [{self.completed}/{len(self.images)}] | {elapsed}s | {format_bytes(total_speed)}/s"
            lines = [ln[:self.width - 1] for ln in ([header] + rows)]
            self._clear_tty_locked()
            sys.stderr.write("\n".join(lines))
            sys.stderr.flush()
            self.rendered_lines = len(lines)

    def pull_one(self, ref):
        st = self.states[ref]
        if image_cached(self.socket_path, ref):
            with self.lock:
                st["phase"] = "cached"
                self.completed += 1
            self.log(f"CACHED {ref}")
            self.emit_line(f"  [OK] [{st['idx']}/{len(self.images)}] {st['name']} (cached)")
            return True

        from_image, tag = split_image_ref(ref)
        params = {"fromImage": from_image}
        if tag:
            params["tag"] = tag
        if self.platform:
            params["platform"] = self.platform
        query = urllib.parse.urlencode(params)
        headers = {}
        auth = load_registry_auth(ref)
        if auth:
            headers["X-Registry-Auth"] = auth

        for attempt in range(1, self.attempts + 1):
            if self.stop_event.is_set():
                return False
            with self.lock:
                st["phase"] = "pulling"
                st["attempt"] = attempt
                st["started"] = time.monotonic()
                st["layers"] = {}
                st["samples"].clear()
                st["error"] = ""
            self.log(f"PULL {ref} attempt={attempt}/{self.attempts}")
            if self.mode == "plain":
                self.emit_line(f"  [..] [{st['idx']}/{len(self.images)}] Pulling {st['name']} (attempt {attempt}/{self.attempts})")

            last_activity = time.monotonic()
            last_plain = last_activity
            last_sig = (0, 0, ())
            waiting_for = "registry response"

            def poll_timeout():
                if self.stop_event.is_set():
                    raise InterruptedError("pull cancelled")
                if not self.idle_timeout:
                    return 1.0
                remaining = self.idle_timeout - (time.monotonic() - last_activity)
                if remaining <= 0:
                    raise TimeoutError(f"no {waiting_for} for {self.idle_timeout}s")
                return min(1.0, remaining)

            conn = UnixHTTPConnection(self.socket_path, timeout=1.0, poll_timeout=poll_timeout)
            try:
                conn.request("POST", f"/images/create?{query}", headers=headers)
                resp = conn.getresponse()
                if resp.status >= 400:
                    body = resp.read(2048).decode("utf-8", "replace").strip()
                    raise RuntimeError(f"HTTP {resp.status}: {body}")

                waiting_for = "download progress"
                last_activity = time.monotonic()
                while not self.stop_event.is_set():
                    raw_line = resp.readline()
                    if not raw_line:
                        break
                    raw_line = raw_line.strip()
                    if not raw_line:
                        continue
                    event = json.loads(raw_line.decode("utf-8", "replace"))
                    if event.get("error") or event.get("errorDetail"):
                        raise RuntimeError(event.get("error") or str(event.get("errorDetail")))
                    lid = event.get("id") or ""
                    status = event.get("status") or ""
                    pd = event.get("progressDetail") or {}
                    cur = int(pd.get("current") or 0)
                    tot = int(pd.get("total") or 0)
                    if self.mode == "raw":
                        bytes_note = f" {format_bytes(cur)}/{format_bytes(tot)}" if tot else ""
                        self.emit_line(f"[{st['name']}] {lid} {status}{bytes_note}".strip())
                    with self.lock:
                        if lid:
                            layer = st["layers"].setdefault(
                                lid, {"status": "", "dl_cur": 0, "dl_tot": 0, "ex_cur": 0, "ex_tot": 0}
                            )
                            prev_status = layer["status"]
                            layer["status"] = status
                            if status == "Downloading":
                                layer["dl_cur"] = max(layer["dl_cur"], cur)
                                layer["dl_tot"] = max(layer["dl_tot"], tot)
                            elif status == "Extracting":
                                layer["ex_cur"] = max(layer["ex_cur"], cur)
                                layer["ex_tot"] = max(layer["ex_tot"], tot)
                            if prev_status != status:
                                self.log(f"{st['name']} {lid}: {status}")
                        dl_cur, dl_tot, ex_cur, ex_tot, done_l, tot_l, a_dl, a_ex, spd, eta = self._calc_stats(st)
                        sig = (dl_cur, ex_cur, tuple((k, v["status"]) for k, v in sorted(st["layers"].items())))
                        now = time.monotonic()
                        if sig != last_sig:
                            last_sig = sig
                            last_activity = now
                            st["samples"].append((now, dl_cur))
                        elif self.idle_timeout > 0 and now - last_activity >= self.idle_timeout:
                            raise TimeoutError(f"no download progress for {self.idle_timeout}s")
                        if self.mode == "plain" and now - last_plain >= 10.0:
                            last_plain = now
                            pct = (dl_cur * 100.0 / dl_tot) if dl_tot > 0 else 0.0
                            self.emit_line(
                                f"  [..] [{st['idx']}/{len(self.images)}] {st['name']} "
                                f"{pct:.1f}% {format_bytes(dl_cur)}/{format_bytes(dl_tot)} "
                                f"{format_bytes(spd)}/s ({done_l}/{tot_l} layers)"
                            )

                if self.stop_event.is_set():
                    return False
                elapsed = time.monotonic() - st["started"]
                with self.lock:
                    dl_cur, dl_tot, *_ = self._calc_stats(st)
                    st["phase"] = "done"
                    self.completed += 1
                total_bytes = max(dl_cur, dl_tot)
                self.log(f"DONE {ref} bytes={total_bytes} elapsed={elapsed:.1f}s")
                size_note = f"{format_bytes(total_bytes)}, " if total_bytes > 0 else ""
                self.emit_line(f"  [OK] [{st['idx']}/{len(self.images)}] {st['name']} ({size_note}{elapsed:.1f}s)")
                return True
            except Exception as exc:
                err_msg = str(exc)
                self.log(f"ERROR {ref} attempt={attempt}/{self.attempts}: {err_msg}")
                with self.lock:
                    st["error"] = err_msg
                    st["phase"] = "retrying" if attempt < self.attempts else "failed"
                self.emit_line(
                    f"  [!!] [{st['idx']}/{len(self.images)}] {st['name']} "
                    f"attempt {attempt}/{self.attempts} failed: {err_msg}"
                )
                if attempt < self.attempts and not self.stop_event.is_set():
                    self.stop_event.wait(self.retry_delay)
            finally:
                try:
                    conn.close()
                except Exception:
                    pass
        return False

    def run(self):
        if not self.images:
            return True

        def ui_loop():
            while not self.stop_event.is_set():
                self.render_tty()
                self.stop_event.wait(0.25)

        ui_thread = threading.Thread(target=ui_loop, daemon=True)
        if self.mode == "tty":
            ui_thread.start()

        all_ok = True
        try:
            with concurrent.futures.ThreadPoolExecutor(max_workers=self.concurrency) as pool:
                futures = [pool.submit(self.pull_one, ref) for ref in self.images]
                for future in concurrent.futures.as_completed(futures):
                    if not future.result():
                        all_ok = False
        finally:
            self.stop_event.set()
            if self.mode == "tty":
                ui_thread.join(timeout=1.0)
                with self.lock:
                    self._clear_tty_locked()
                    sys.stderr.flush()
            self.close()
        return all_ok


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--socket", default="/var/run/docker.sock")
    parser.add_argument("--images-file", required=True)
    parser.add_argument("--label", default="images")
    parser.add_argument("--progress", choices=("tty", "plain", "raw"), default="plain")
    parser.add_argument("--width", type=int, default=100)
    parser.add_argument("--concurrency", type=int, default=2)
    parser.add_argument("--attempts", type=int, default=3)
    parser.add_argument("--idle-timeout", type=int, default=300)
    parser.add_argument("--retry-delay", type=float, default=5.0)
    parser.add_argument("--log-file", default="")
    parser.add_argument("--platform", default="")
    args = parser.parse_args(argv)

    with open(args.images_file, encoding="utf-8") as fp:
        images = [line.strip() for line in fp if line.strip()]

    supervisor = PullSupervisor(
        socket_path=args.socket,
        images=images,
        label=args.label,
        mode=args.progress,
        width=args.width,
        concurrency=args.concurrency,
        attempts=args.attempts,
        idle_timeout=args.idle_timeout,
        retry_delay=args.retry_delay,
        log_path=args.log_file,
        platform=args.platform,
    )

    def handle_signal(_signum, _frame):
        supervisor.stop_event.set()

    signal.signal(signal.SIGINT, handle_signal)
    signal.signal(signal.SIGTERM, handle_signal)

    ok = supervisor.run()
    return 0 if ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
