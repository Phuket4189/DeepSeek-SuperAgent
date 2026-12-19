"""Read-only, host-configured probes. No URL or command is accepted from an event."""

import ast
import hashlib
import http.client
import json
import math
import os
import re
import shutil
import subprocess
import time
from dataclasses import dataclass
from pathlib import Path

import shape
from routing import LABELS

KINDS = {"http", "service", "disk", "terminal", "journal", "python", "folder"}
STATES = {"auto", "observe", "off"}
UNITS = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9_.@-]{0,94}\.service")
ENUMS = {
    "ok",
    "healthy",
    "error",
    "degraded",
    "ready",
    "up",
    "down",
    "failed",
    "running",
    "active",
    "inactive",
    "activating",
    "deactivating",
    "unknown",
    "maintenance",
    "unhealthy",
    "success",
    "offline",
}
COUNTERS = ("http5xx", "traceback", "oom", "exception", "timeout")
MAX_BODY = 65536


@dataclass(frozen=True)
class Target:
    id: str
    label: str
    kind: str
    interval: int = 30
    failures: int = 2
    recoveries: int = 2
    mode: str = "auto"
    unit: str = ""
    port: int = 0
    path: str = ""
    field: str = ""
    expected: object = None
    cpu_max: int = 0
    free_min: int = 0
    node: str = ""
    min_errors: int = 1
    latency_ms: int = 0
    exercise: bool = False
    group: str = ""
    fixture: str = ""
    track_shape: bool = False
    shape_epoch: int = 1

    def __post_init__(self):
        if not re.fullmatch(r"[a-z][a-z0-9_-]{0,45}", self.id):
            raise ValueError("invalid source id")
        if (
            not re.fullmatch(r"[\w ·.（）()-]{1,42}", self.label)
            or self.kind not in KINDS
            or self.mode not in STATES
        ):
            raise ValueError("invalid source label, kind or mode")
        for value, low, high in (
            (self.interval, 3 if self.exercise else 10, 3600),
            (self.failures, 1, 15),
            (self.recoveries, 1, 15),
            (self.latency_ms, 0, 60000),
            (self.min_errors, 1, 10000),
        ):
            if type(value) is not int or not low <= value <= high:
                raise ValueError("invalid threshold")
        if self.kind in ("service", "journal") and not UNITS.fullmatch(self.unit):
            raise ValueError("invalid unit")
        if (
            type(self.track_shape) is not bool
            or (self.track_shape and self.kind != "http")
            or type(self.shape_epoch) is not int
            or self.shape_epoch < 1
        ):
            raise ValueError("invalid shape policy")
        if self.kind == "http":
            if type(self.port) is not int or not 1 <= self.port <= 65535:
                raise ValueError("invalid loopback port")
            if (
                not re.fullmatch(r"/[A-Za-z0-9._/-]{0,160}", self.path)
                or ".." in self.path
                or "//" in self.path
            ):
                raise ValueError("invalid check path")
            if self.field:
                if not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_.]{0,63}", self.field):
                    raise ValueError("invalid JSON field")
                if visible(self.expected) != self.expected or self.expected is None:
                    raise ValueError(
                        "expected value must be numeric, boolean or an allowed status"
                    )
        if self.group and not re.fullmatch(r"[a-z0-9_-]{1,40}", self.group):
            raise ValueError("invalid group")
        if self.fixture and not (
            self.exercise
            and self.fixture == "receipt-v1"
            and self.kind == "http"
            and self.field == "total"
            and self.expected == 46
        ):
            raise ValueError("exercise targets only")
        if self.kind == "python":
            path = Path(self.path)
            if (
                not path.is_absolute()
                or len(path.parts) < 4
                or path.parts[1] not in ("opt", "srv")
                or ".." in path.parts
                or path.suffix != ".py"
            ):
                raise ValueError(
                    "expected a configured Python entry point under /opt or /srv"
                )
        if self.kind in ("terminal", "folder") and self.node not in LABELS:
            raise ValueError("invalid device")
        if self.kind == "folder" and (
            self.id != "inbox-" + self.node or self.mode == "observe"
        ):
            raise ValueError("folder ID and device must match; select auto or off")
        if self.kind in ("disk", "terminal"):
            if (
                type(self.free_min) is not int
                or not 0 <= self.free_min <= 100000
                or type(self.cpu_max) is not int
                or not 0 <= self.cpu_max <= 100
            ):
                raise ValueError("invalid resource threshold")
            if not self.free_min and not (self.kind == "terminal" and self.cpu_max):
                raise ValueError("no resource threshold")
        if type(self.exercise) is not bool:
            raise ValueError("invalid exercise flag")

    @property
    def key(self):
        return self.id

    def policy(self):
        if self.kind == "http":
            text = "HTTP 2xx"
            if self.field:
                text += f" · {self.field} = {self.expected}"
            if self.latency_ms:
                text += f" · ≤ {self.latency_ms} ms"
            if self.track_shape:
                text += " · 字段基线"
            return text
        if self.kind == "python":
            return "入口文件指纹与语法 · 版本变化时复查"
        if self.kind == "folder":
            return "专用收件目录 · 本地统计与校验"
        if self.kind == "service":
            return "进程运行 · 5 分钟内重启少于 3 次"
        if self.kind == "journal":
            return f"近 2 分钟异常计数 < {self.min_errors}"
        fields = []
        if self.free_min:
            fields.append(f"可用空间 ≥ {self.free_min} GiB")
        if self.cpu_max:
            fields.append(f"CPU < {self.cpu_max}%")
        return " · ".join(fields)


def visible(value):
    if type(value) is bool:
        return value
    if type(value) in (int, float) and abs(value) <= 10**12 and math.isfinite(value):
        return value
    if type(value) is str and value in ENUMS:
        return value
    return None


def load_targets(filename):
    if not filename or not Path(filename).exists():
        return [], False, 0
    cfg = json.loads(Path(filename).read_text(encoding="utf-8"))
    raw = cfg.get("targets", [])
    if type(raw) is not list or len(raw) > 24:
        raise ValueError("too many targets")
    targets = [Target(**x) for x in raw]
    if len({t.id for t in targets}) != len(targets):
        raise ValueError("duplicate target")
    budget = cfg.get("daily_model_limit", 6)
    if type(budget) is not int or not 0 <= budget <= 50:
        raise ValueError("invalid daily budget")
    return targets, cfg.get("model_advice") is True, budget


def result(ok, code, **facts):
    return dict(ok=ok, code=code, **facts)


def inspect_json(body, target):
    if len(body) > MAX_BODY:
        return result(False, "response_too_large")
    try:
        value = json.loads(body)
    except (ValueError, RecursionError, UnicodeError):
        return result(False, "invalid_json")
    extra = {"_shape": shape.fingerprint(value)} if target.track_shape else {}
    if not target.field:
        return result(True, "ok", **extra)
    for key in target.field.split("."):
        if type(value) is not dict or key not in value:
            return result(
                False, "missing_field", field=target.field, expected=target.expected
            )
        value = value[key]
    valid = type(value) is type(target.expected) and value == target.expected
    # Never store arbitrary response strings, secrets, objects or body excerpts.
    return result(
        valid,
        "ok" if valid else "wrong_value",
        field=target.field,
        expected=target.expected,
        actual=visible(value),
        **extra,
    )


def probe_http(target):
    start = time.monotonic()
    conn = http.client.HTTPConnection("127.0.0.1", target.port, timeout=3)
    try:
        conn.request(
            "GET",
            target.path,
            headers={
                "User-Agent": "SuperAgent-Observer/2",
                "Accept": "application/json",
                "Connection": "close",
            },
        )
        res = conn.getresponse()
        if not 200 <= res.status < 300:
            data = result(False, "http_status")
        elif target.field or target.track_shape:
            data = inspect_json(res.read(MAX_BODY + 1), target)
        else:
            data = result(True, "ok")
        data.update(status=res.status, ms=round((time.monotonic() - start) * 1000))
        if data["ok"] and target.latency_ms and data["ms"] > target.latency_ms:
            data.update(ok=False, code="slow", limit_ms=target.latency_ms)
        return data
    except TimeoutError:
        return result(False, "timeout")
    except (OSError, http.client.HTTPException):
        return result(False, "connection_error")
    finally:
        conn.close()


def service(target):
    try:
        proc = subprocess.run(
            [
                "/usr/bin/systemctl",
                "show",
                "-p",
                "ActiveState,NRestarts,InvocationID",
                "--",
                target.unit,
            ],
            capture_output=True,
            text=True,
            timeout=4,
            env={"PATH": "/usr/bin:/bin", "LANG": "C"},
        )
        props = dict(
            line.split("=", 1) for line in proc.stdout.splitlines() if "=" in line
        )
        state = props.get("ActiveState", "unknown")
        if proc.returncode or state not in ENUMS:
            return result(None, "sensor_error")
        active = state == "active"
        invocation = props.get("InvocationID", "")
        extra = {}
        if (
            active
            and re.fullmatch("[a-f0-9]{32}", invocation)
            and invocation != "0" * 32
        ):
            extra["release"] = hashlib.sha256(invocation.encode()).hexdigest()[:16]
        return result(
            active,
            "ok" if active else "service_down",
            state=state,
            restarts=int(props.get("NRestarts", 0)),
            **extra,
        )
    except (OSError, subprocess.SubprocessError, ValueError):
        return result(None, "sensor_error")


def resources(target, nodes):
    if target.kind == "terminal":
        n = nodes.get(target.node, {})
        if not n.get("online"):
            return result(None, "device_offline")
        free, load = n.get("free_gb"), n.get("load")
    else:
        free = shutil.disk_usage("/").free // (1024**3)
        load = None
    if free is None or (target.cpu_max and load is None):
        return result(None, "sensor_error")
    facts = dict(free_gb=free)
    if load is not None:
        facts["load"] = round(load, 1)
    if target.free_min and free < target.free_min:
        return result(False, "disk_low", limit=target.free_min, **facts)
    if target.cpu_max and load >= target.cpu_max:
        return result(False, "cpu_high", limit=target.cpu_max, **facts)
    return result(True, "ok", **facts)


def journal(target, root=Path("/run")):
    try:
        filename = (
            root
            / ("superagent-signals-" + target.unit.removesuffix(".service"))
            / "counts.json"
        )
        raw = json.loads(filename.read_bytes()[:2048])
        if type(raw.get("ts")) is not int or not -5 <= time.time() - raw["ts"] < 45:
            return result(None, "stale_log")
        counts = {k: raw[k] for k in COUNTERS}
        if not all(type(n) is int and 0 <= n <= 10**8 for n in counts.values()):
            raise ValueError()
        n = sum(counts.values())
        return result(
            n < target.min_errors,
            "errors" if n >= target.min_errors else "ok",
            total=n,
            **counts,
        )
    except (ValueError, KeyError, TypeError, AttributeError, OSError):
        return result(None, "stale_log")


def check_release(target):
    f = Path(target.path)
    try:
        if f.resolve() != f or not f.is_file() or f.stat().st_size > 512 * 1024:
            return result(None, "sensor_error")
        with f.open("rb") as inp:
            body = inp.read(512 * 1024 + 1)
        if len(body) > 512 * 1024:
            return result(None, "sensor_error")
        fingerprint = hashlib.sha256(body).hexdigest()[:16]
        try:
            # Parsing does not import the deployed module or run its code.
            ast.parse(body.decode("utf-8-sig"))
        except SyntaxError as exc:
            return result(False, "syntax", line=exc.lineno or 0, release=fingerprint)
        return result(True, "ok", release=fingerprint)
    except (ValueError, OSError, RecursionError, RuntimeError):
        return result(None, "sensor_error")


def read(target, nodes):
    if target.kind == "python":
        return check_release(target)
    if target.kind == "http":
        return probe_http(target)
    if target.kind == "service":
        return service(target)
    if target.kind == "journal":
        return journal(target)
    return resources(target, nodes)


def context():
    # Local coarse context only. Never read process arguments, environment or source files.
    return {
        "server_free_gb": shutil.disk_usage("/").free // (1024**3),
        "load_1m": round(os.getloadavg()[0], 2) if hasattr(os, "getloadavg") else None,
        "server_cores": os.cpu_count() or 1,
    }
