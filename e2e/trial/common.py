"""Shared helpers for the sharing trial. TEST ONLY.

Each trial talks to a Service of the running e2e stack through its real API
and prints a transcript: who asked, the request, the status and what came
back. Tokens and passwords are never printed.
"""

from __future__ import annotations

import base64
import json
import secrets
import subprocess
import sys
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

E2E = Path(__file__).resolve().parent.parent
PROJECT = "bookhoard-e2e"


def credentials() -> dict[str, str]:
    path = E2E / ".generated" / "credentials.env"
    if not path.exists():
        raise SystemExit("trial: no e2e/.generated/credentials.env; start the stack with e2e/up.sh")
    return dict(line.split("=", 1) for line in path.read_text().splitlines() if "=" in line and line[0] != "#")


def throwaway_password() -> str:
    """A password for an account the trial makes and deletes again."""
    return "e2e-test-only-" + secrets.token_hex(12)


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        return None


_OPENER = urllib.request.build_opener(_NoRedirect)


class Client:
    """One identity talking to one Service. Never raises on an HTTP status."""

    def __init__(self, base: str, who: str, token: str = "", basic: tuple[str, str] | None = None):
        self.base, self.who, self.token, self.basic = base.rstrip("/"), who, token, basic

    def call(self, method: str, path: str, body=None, headers: dict | None = None, limit: int = 4 << 20):
        send = {"Accept": "application/json, */*"}
        data = None
        if body is not None:
            data = json.dumps(body).encode()
            send["Content-Type"] = "application/json"
        if self.token:
            send["Authorization"] = f"Bearer {self.token}"
        if self.basic:
            send["Authorization"] = "Basic " + base64.b64encode(":".join(self.basic).encode()).decode()
        send.update(headers or {})
        request = urllib.request.Request(self.base + path, data=data, method=method, headers=send)
        try:
            with _OPENER.open(request, timeout=60) as response:
                status, raw, kind = response.status, response.read(limit), response.headers.get("Content-Type", "")
        except urllib.error.HTTPError as error:
            status, raw, kind = error.code, error.read(limit), error.headers.get("Content-Type", "")
        parsed = None
        if "json" in kind:
            try:
                parsed = json.loads(raw)
            except ValueError:
                parsed = None
        return status, parsed, raw, kind


class Transcript:
    def __init__(self):
        self.rows: list[tuple] = []

    def heading(self, text: str) -> None:
        print(f"\n## {text}\n", flush=True)

    def say(self, text: str) -> None:
        print(f"   {text}", flush=True)

    def ask(self, client: Client, method: str, path: str, body=None, *, see=None, headers=None, show: str | None = None):
        """Send one request and print one line. `see` turns the answer into a
        short note; `show` replaces a path that would print an identifier."""
        status, parsed, raw, kind = client.call(method, path, body, headers)
        note = ""
        if see is not None and status < 300:
            try:
                note = see(parsed if parsed is not None else raw)
            except Exception as error:  # a note must never stop the trial
                note = f"(unreadable: {type(error).__name__})"
        elif status < 300 and parsed is None:
            note = f"{len(raw)} bytes {kind.split(';')[0]}"
        print(f"   {client.who:<14} {method:<6} {show or path:<58} -> {status}  {note}".rstrip(), flush=True)
        self.rows.append((client.who, method, show or path, status, note))
        return status, parsed, raw


def docker(*args: str) -> str:
    done = subprocess.run(["docker", *args], capture_output=True, text=True)
    if done.returncode:
        raise SystemExit(f"trial: docker {' '.join(args[:4])} failed: {done.stderr.strip()}")
    return done.stdout


def container(service: str) -> str:
    found = docker("ps", "-q", "--filter", f"label=com.docker.compose.project={PROJECT}",
                   "--filter", f"label=com.docker.compose.service={service}").split()
    if not found:
        raise SystemExit(f"trial: the {service} container is not running; start the stack with e2e/up.sh")
    return found[0]


def inside(service: str, script: str, user: str = "0") -> str:
    return docker("exec", "-u", user, container(service), "sh", "-c", script)


def titles(items, key=lambda i: i) -> str:
    names = sorted(key(i) for i in items)
    return f"{len(names)}: " + ", ".join(names) if names else "0"


if __name__ == "__main__":
    sys.exit("run abs_trial.py or grimmory_trial.py")
