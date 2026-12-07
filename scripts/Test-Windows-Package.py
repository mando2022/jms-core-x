"""Smoke-test one Windows QA ZIP on an isolated Windows Actions runner."""
import contextlib
import hashlib
import http.cookiejar
import json
import os
import platform
import secrets
import shutil
import sqlite3
import struct
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
import zipfile
from pathlib import Path

arch, package_dir = sys.argv[1:]
base_url = "http://127.0.0.1:8585"


def digest(data):
    return hashlib.sha256(data).hexdigest()


def fetch(path, opener, payload=None):
    data = None if payload is None else json.dumps(payload).encode()
    request = urllib.request.Request(base_url + path, data=data)
    if data is not None:
        request.add_header("Content-Type", "application/json")
    with opener.open(request, timeout=4) as response:
        return response.read()


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


@contextlib.contextmanager
def running(package, local_app_data):
    env = {**os.environ, "LOCALAPPDATA": str(local_app_data)}
    with tempfile.TemporaryFile() as log:
        proc = subprocess.Popen(
            ["cmd.exe", "/d", "/c", "START-CORE-X-QA.cmd"],
            cwd=package, env=env, stdin=subprocess.DEVNULL,
            stdout=log, stderr=subprocess.STDOUT,
        )
        try:
            opener = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                                              urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
            for _ in range(100):
                try:
                    response = json.loads(fetch("/api/auth/me", opener))
                    require(response.get("ok"), "Authentication API unavailable")
                    break
                except (urllib.error.URLError, TimeoutError):
                    if proc.poll() is not None:
                        raise RuntimeError(f"Launcher terminated ({proc.returncode})")
                    time.sleep(.25)
            else:
                raise RuntimeError("Timed out waiting for local HTTP server")
            yield opener
        finally:
            if proc.poll() is None:
                subprocess.run(["taskkill", "/T", "/F", "/PID", str(proc.pid)],
                               stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=20)
            proc.wait(timeout=20)


def check_browser(temp_dir):
    browser = shutil.which("chrome") or shutil.which("msedge")
    if not browser:
        candidates = [Path(os.environ[var]) / suffix for var in ("PROGRAMFILES", "PROGRAMFILES(X86)")
                      for suffix in ("Google/Chrome/Application/chrome.exe",
                                     "Microsoft/Edge/Application/msedge.exe")]
        browser = str(next(p for p in candidates if p.is_file()))
    run = subprocess.run([browser, "--headless", "--disable-gpu", "--no-first-run",
                          "--no-default-browser-check", "--disable-background-networking",
                          "--no-proxy-server", "--virtual-time-budget=8000", "--dump-dom",
                          f"--user-data-dir={temp_dir / 'browser'}", base_url + "/login"],
                         stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=65)
    require(run.returncode == 0 and b'placeholder="Username"' in run.stdout
            and b'type="password"' in run.stdout, "Login UI did not render")
    print("Browser rendered Core-X username and password fields.")


def verify_package(path, package):
    with zipfile.ZipFile(path) as archive:
        require(archive.testzip() is None, "Invalid archive CRC")
        archive.extractall(package)
    manifest = json.loads((package / "release-manifest.json").read_text(encoding="utf-8-sig"))
    require(manifest["architecture"] == arch, "Wrong manifest architecture")
    members = {p.relative_to(package).as_posix() for p in package.rglob("*") if p.is_file()}
    require(members == {"release-manifest.json", *manifest["files"]}, "Manifest file set differs")
    for name, expected in manifest["files"].items():
        require(digest((package / name).read_bytes()) == expected, "Hash mismatch: " + name)

    exe = package / "Core-X.exe"
    data = exe.read_bytes()
    pe = struct.unpack_from("<I", data, 0x3c)[0]
    require(data[:2] == b"MZ" and data[pe:pe+4] == b"PE\0\0", "Not a Windows executable")
    machine = struct.unpack_from("<H", data, pe + 4)[0]
    magic = struct.unpack_from("<H", data, pe + 24)[0]
    require((machine, magic) == {"x64": (0x8664, 0x20B), "x86": (0x14C, 0x10B)}[arch],
            "Incorrect PE architecture")
    version = subprocess.check_output([exe, "--version"], timeout=15)
    require(b"QA ONLY" in version and b"2.0.2" in version, "Wrong version or edition")
    hashes = {key.removeprefix("frontend-v2/dist/"): value for key, value in manifest["files"].items()
              if key.startswith("frontend-v2/dist/")}
    frontend_digest = digest(json.dumps(hashes, sort_keys=True, separators=(",", ":")).encode())
    print(f"ARCH={arch} EXE_SHA256={digest(data)} FRONTEND_SHA256={frontend_digest} "
          f"INDEX_SHA256={hashes['index.html']} FRONTEND_FILES={len(hashes)}", flush=True)


def main():
    require(sys.platform == "win32", "Native Windows runner required")
    require(platform.machine().lower() in {"amd64", "x86_64"}, "Expected AMD64 Windows runner")
    print("Host:", platform.platform(), "process:", platform.machine(), "target:", arch)
    path, = Path(package_dir).glob("*.zip")
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as temp:
        root = Path(temp)
        package = root / "release"
        profile = root / "local-app-data"
        profile.mkdir()
        verify_package(path, package)
        credentials = {"username": "qaoperator", "password": secrets.token_urlsafe(32)}
        with running(package, profile) as opener:
            state = json.loads(fetch("/api/auth/me", opener))
            require(not state["bootstrapped"] and not state["authenticated"], "Expected fresh profile")
            check_browser(root)
            created = json.loads(fetch("/api/auth/bootstrap", opener, credentials))
            require(created["ok"] and created["role"] == "admin", "Local admin creation failed")
            state = json.loads(fetch("/api/auth/me", opener))
            require(state["authenticated"] and state["role"] == "admin", "Session creation failed")
            require(isinstance(json.loads(fetch("/api/dashboard/summary", opener)), dict),
                    "Dashboard failed to return JSON")
        with running(package, profile) as opener:
            state = json.loads(fetch("/api/auth/me", opener))
            require(state["bootstrapped"] and not state["authenticated"], "Restart persistence failed")
            login = json.loads(fetch("/api/auth/login", opener, credentials))
            require(login["ok"] and login["role"] == "admin", "Admin login after restart failed")
        dbs = list(profile.rglob("trusted.db"))
        require(len(dbs) == 1, "Expected one trusted database")
        with sqlite3.connect(dbs[0].as_uri() + "?mode=ro", uri=True) as conn:
            require(conn.execute("PRAGMA quick_check").fetchall() == [("ok",)], "SQLite integrity failure")
        print("PASS: complete manifest, native PE, version, launcher, browser login UI, "
              "local bootstrap, authenticated dashboard, persisted login and SQLite integrity.")


if __name__ == "__main__":
    main()
