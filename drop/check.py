#!/usr/bin/env python3
"""Run the packaged SitesDrop guest on loopback with temporary, synthetic data."""

import argparse
import concurrent.futures
import contextlib
import http.client
import json
import os
from pathlib import Path
import secrets
import signal
import socket
import sqlite3
import subprocess
import tempfile
import time
import zipfile
import io


DOMAIN = "sites.example.test"
OWNER = "owner@sites.example.test"
APP = "d-1234567890abcde"
PUBLIC_ROUTE = "/api/bundle/auth-mode"


def require(ok, message):
    if not ok:
        raise AssertionError(message)


def check_manifest(binary, directory):
    args = [binary, "--drop-manifest"]
    options = dict(cwd=directory, env={"HOME": str(directory), "TMPDIR": str(directory)},
                   capture_output=True, timeout=10)
    first = subprocess.run(args, check=True, **options)
    second = subprocess.run(args, check=True, **options)
    require(first.stdout == second.stdout and not first.stderr and not second.stderr,
            "manifest output should be deterministic and clean")
    manifest = json.loads(first.stdout)
    require(isinstance(manifest.get("version"), str) and manifest.pop("version"), "missing build version")
    require(manifest == {
        "schema": "drop.manifest/v1", "app": "sites",
        "display_name": "PocketContext Sites",
        "summary": "Static websites, first-party analytics, contact forms, media library and instant rollbacks.",
        "env_contract": "drop/v2",
        "readiness_path": "/up",
        "identity_login_path": "/api/drop/sign-in",
        "http_port": 8080, "hook_port": 8081,
        "health": "tcp", "hooks": ["suspend", "resume", "terminate"],
        "requires": ["persistent_volume", "verified_owner_email", "sign_in_email"],
        "optional": ["s3_replica", "platform_backup_v1", "identity_login_v1", "custom_domain_v1", "wake_stream_v1"],
        "minimum": {"memory_mib": 256, "cpu_quarters": 1, "disk_mib": 1024},
    }, "unexpected Drop manifest")
    invalid = subprocess.run([*args, "extra"], **options)
    require(invalid.returncode != 0 and not invalid.stdout, "manifest accepted extra arguments")
    require(not list(directory.iterdir()), "manifest wrote files during inspection")
    print("PASS deterministic manifest without guest configuration or local state", flush=True)


def loopback_ports():
    # Hold all three until chosen so the OS cannot return a duplicate.
    with contextlib.ExitStack() as ports:
        return [reserve_port(ports) for _ in range(3)]


def reserve_port(stack):
    listener = stack.enter_context(socket.socket())
    listener.bind(("127.0.0.1", 0))
    return listener.getsockname()[1]


class Guest:
    def __init__(self, binary, scratch, volume, replica, **settings):
        self.binary = binary
        self.volume = volume
        self.remote = replica
        self.public, self.hooks, backend = loopback_ports()
        self.token = secrets.token_urlsafe(24)
        # Keep the caller's home, credentials, and services out of this run.
        self.env = {
            "PATH": os.defpath, "HOME": str(scratch), "TMPDIR": str(scratch),
            "NIBRUN_DATA_DIR": str(volume), "CREW_DROP_APP_ID": APP,
            "AWS_REGION": "eu-north-1", "AWS_WORKLOAD_IDENTITY": "async",
            "AWS_EC2_METADATA_DISABLED": "true",
            "CREW_DROP_PUBLIC_ADDR": f"127.0.0.1:{self.public}",
            "NIBRUN_HOOK_PORT": str(self.hooks),
            "CREW_DROP_HOOK_ADDR": f"127.0.0.1:{self.hooks}",
            "CREW_DROP_BACKEND_ADDR": f"127.0.0.1:{backend}",
            "NIBRUN_HOOK_TOKEN": self.token, "CREW_DROP_WAIT": "25s",
            "CREW_DROP_HOOK_TIMEOUT": "25s", "POCKETCONTEXT_DOMAIN": DOMAIN,
            "DROP_OWNER_EMAIL": OWNER,
            **settings,
        }
        if replica:
            self.env["CREW_DROP_FILE_REPLICA"] = str(replica)

    def __enter__(self):
        self.log = tempfile.TemporaryFile()
        self.proc = subprocess.Popen(
            [self.binary, "drop-serve"], env=self.env, stdin=subprocess.DEVNULL,
            stdout=self.log, stderr=subprocess.STDOUT, start_new_session=True,
        )
        try:
            self.until(self.tcp_listening, "public TCP listener")
        except BaseException:
            self.close(True)
            raise
        return self

    def tcp_listening(self):
        with socket.create_connection(("127.0.0.1", self.public), timeout=1):
            return True

    def __exit__(self, kind, exc, tb):
        self.close(kind is not None)

    def close(self, failed):
        try:
            self.proc.terminate()
            self.proc.wait(timeout=12)
        except subprocess.TimeoutExpired:
            os.killpg(self.proc.pid, signal.SIGKILL)
            self.proc.wait()
            if not failed:
                raise RuntimeError("supervisor did not exit on SIGTERM")
        finally:
            if failed:
                self.log.seek(0)
                print(self.log.read().decode(errors="replace")[-1800:], flush=True)
            self.log.close()

    def request(self, path, *, private=False, method="GET", auth=False, body=None, extra_headers=None):
        headers = {"Host": DOMAIN}
        if auth:
            headers["Authorization"] = "Bearer " + self.token
        if extra_headers:
            headers.update(extra_headers)
        if body is not None and not isinstance(body, (bytes, bytearray)):
            headers["Content-Type"] = "application/json"
            body = json.dumps(body)
        port = self.hooks if private else self.public
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=30)
        try:
            conn.request(method, path, body=body, headers=headers)
            response = conn.getresponse()
            return response.status, response.read()
        finally:
            conn.close()

    def status(self):
        status, raw = self.request("/status", private=True, auth=True)
        require(status == 200, f"private status returned {status}")
        return json.loads(raw)

    def until(self, condition, label, limit=70):
        deadline = time.monotonic() + limit
        while time.monotonic() < deadline:
            require(self.proc.poll() is None, f"supervisor exited while waiting for {label}")
            try:
                if value := condition():
                    return value
            except ConnectionError:
                pass
            time.sleep(0.025)
        raise TimeoutError(f"timed out waiting for {label}")

    def control(self, path):
        code, _ = self.request(path, private=True, auth=True, method="POST")
        require(code == 200, f"{path} returned {code}")

    def sites_route(self, name, payload):
        code, _ = self.request("/api/context/" + name, method="POST", body=payload)
        require(code == 401, f"anonymous POST /api/context/{name} returned {code}, expected 401 from Sites's registered route")

    def sites_routes(self):
        self.sites_route("query", {"sql":"SELECT 1"})
        self.sites_route("search", {})

    def public_ok(self):
        code, raw = self.request(PUBLIC_ROUTE)
        require(code == 200 and json.loads(raw).get("mode") == "email", f"hosted auth mode returned {code}: {raw[:120]!r}")


def durable_rows(volume):
    path = volume / "sites/private/live/data.db"
    with contextlib.closing(sqlite3.connect(path.as_uri() + "?mode=ro", uri=True)) as db:
        integrity = db.execute("PRAGMA integrity_check").fetchall()
        require(integrity == [("ok",)], f"SQLite integrity check returned {integrity[:1]}")
        owners = db.execute("SELECT id, email FROM users ORDER BY id").fetchall()
        require(len(owners) == 1 and owners[0][1] == OWNER, "expected exactly the synthetic owner")
        app_ids = db.execute("SELECT app_id FROM _sites_drop_identity").fetchall()
        require(app_ids == [(APP,)], "database belongs to another application")
        return owners[0], app_ids[0]


def check_trial(binary, scratch):
    source, replica = scratch / "trial", scratch / "paid-replica"
    with Guest(binary, scratch, source, None, CREW_DROP_BOOTSTRAP="1") as guest:
        guest.public_ok()
        guest.sites_routes()
        guest.until(lambda: guest.status()["replication_state"] == "disabled", "local trial")
        owner = durable_rows(source)
        code, raw = guest.request("/hooks/suspend", private=True, method="POST", auth=True)
        require(code == 200 and json.loads(raw)["replication"] == "disabled", "trial suspend failed")
        guest.control("/hooks/resume")
    with Guest(binary, scratch, source, replica) as guest:
        guest.public_ok()
        require(guest.status()["boot_mode"] == "local", "upgrade did not reopen the local database")
        guest.until(lambda: guest.status()["replication_state"] == "ready", "first paid replica")
        guest.control("/control/sync")
    with Guest(binary, scratch, scratch / "restored-trial", replica) as guest:
        guest.public_ok()
        require(durable_rows(guest.volume) == owner, "promotion changed the database or owner")
    print("PASS local trial, hook flush, paid promotion and recovery", flush=True)


def check(binary, scratch):
    replica, source = scratch / "replica", scratch / "source"
    with Guest(binary, scratch, source, replica, CREW_DROP_BOOTSTRAP="1") as guest:
        guest.public_ok()
        require(guest.status()["boot_mode"] == "new", "expected explicit initial enrollment")
        code, _ = guest.request("/status", private=True)
        require(code == 401, "private status accepted an anonymous caller")
        code, _ = guest.request("/status", auth=True)
        require(code == 404, "control status is reachable on the public listener")
        code, _ = guest.request("/ready")
        require(code == 404, "public listener still implements a synthetic readiness route")
        for method, path in (("GET", "/health"), ("POST", "/hooks/start")):
            code, _ = guest.request(path, private=True, auth=True, method=method)
            require(code == 404, f"private listener unexpectedly served {method} {path}")
        guest.sites_routes()
        baseline = durable_rows(source)
        # Native Go hooks and embedded assets require no unpacked pb_hooks cache.
        unpacked_hooks = list(scratch.rglob("pb_hooks/integrity.pb.js"))
        require(not unpacked_hooks, "unexpected unpacked pb_hooks cache in scratch")
        guest.until(lambda: guest.status()["replication_state"] == "ready", "filesystem replica")
        guest.control("/control/sync")
        # Exercise platform_backup_v1 export, restore staging, supervisor restart and receipt verification.
        code, archive = guest.request("/control/backup", private=True, auth=True)
        require(code == 200 and len(archive) > 0, f"/control/backup returned {code}")
        with zipfile.ZipFile(io.BytesIO(archive)) as zf:
            manifest = json.loads(zf.read("manifest.json"))
            require(manifest.get("format") == "drop-backup/v1" and manifest.get("app") == "sites", f"unexpected backup manifest: {manifest}")
            require("local/data.db" in zf.namelist(), "backup archive missing local/data.db")
        job_id = "smoke-restore-job-1"
        code, body = guest.request(
            "/control/restore",
            private=True,
            method="POST",
            auth=True,
            body=archive,
            extra_headers={"Content-Type": "application/zip", "X-Drop-Job": job_id, "X-Drop-Source-App": APP},
        )
        require(code == 202, f"/control/restore returned {code}: {body}")

        def restore_applied():
            st, raw = guest.request("/control/restore-status", private=True, auth=True, extra_headers={"X-Drop-Job": job_id})
            return st == 200 and json.loads(raw).get("state") == "applied"

        guest.until(restore_applied, "platform backup restore receipt")
        guest.public_ok()
        guest.sites_routes()
        require(durable_rows(source) == baseline, "platform restore changed owner or identity")
    print("PASS first boot, public/private routing, Sites authorization, durable sync and platform_backup_v1 round-trip", flush=True)

    # A legacy VM left a broken unpacked hook cache on its durable volume.
    # Recreate that condition and verify the Go binary ignores it cleanly.
    persistent_cache = source / "sites/app"
    if persistent_cache.is_symlink():
        persistent_cache.unlink()
    hook = persistent_cache / "legacy-hook-cache" / "pb_hooks/integrity.pb.js"
    hook.parent.mkdir(parents=True, exist_ok=True)
    (hook.parents[1] / ".complete").touch()
    hook.write_bytes(b"")
    missing_token = scratch / "no-such-token"
    with Guest(binary, scratch, source, None, CREW_DROP_BUCKET="synthetic-unused",
               AWS_ROLE_ARN="arn:aws:iam::123456789012:role/unused",
               AWS_WEB_IDENTITY_TOKEN_FILE=str(missing_token), CREW_DROP_HOLD_HOOKS="1") as guest:
        guest.until(guest.status, "protected hook listener")
        with concurrent.futures.ThreadPoolExecutor(1) as pool:
            blocked = pool.submit(guest.control, "/hooks/resume")
            guest.until(lambda: guest.status()["hook_waiters"] == 1, "held lifecycle request")
            guest.public_ok()
            guest.sites_routes()
            state = guest.status()
            require(state["boot_mode"] == "local" and state["data_state"] == "ready", "expected a live local database")
            require(not blocked.done() and state["replication_state"] != "ready" and not missing_token.exists(),
                    "first public request did not precede lifecycle and AWS readiness")
            require(durable_rows(source) == baseline, "local restart changed owner or identity")
            guest.control("/control/release?gate=hooks")
            blocked.result(timeout=5)
    print("PASS local Sites routes recovered from an incomplete cache with a blocked hook and absent AWS token", flush=True)

    target = scratch / "target"
    with Guest(binary, scratch, target, replica, CREW_DROP_HOLD_RECOVERY="1") as guest:
        with concurrent.futures.ThreadPoolExecutor(3) as pool:
            requests = [
                pool.submit(guest.public_ok),
                pool.submit(guest.sites_route, "query", {"sql": "SELECT 1"}),
                pool.submit(guest.sites_route, "search", {}),
            ]

            def pending_recovery():
                state = guest.status()
                if state["data_waiters"] == 3 and state["recovery_attempts"] > 0:
                    return state

            state = guest.until(pending_recovery, "three pending public requests and a recovery worker")
            require(state["recovery_attempts"] == 1 and state["restore_attempts"] == 0,
                    "cold worker started multiple attempts or bypassed the recovery gate")
            require(not (target / "sites/private/live/data.db").exists(), "cold start opened a live database early")
            guest.control("/control/release?gate=recovery")
            for result in requests:
                result.result(timeout=30)
        state = guest.status()
        require(state["boot_mode"] == "recovered" and state["restore_attempts"] == state["recovery_attempts"] == 1,
                "queued requests did not share exactly one restore")
        guest.sites_routes()
        require(durable_rows(target) == baseline, "restored owner or identity differs from source")
    print("PASS three first requests shared one restore; SQLite integrity, owner ID and app binding match", flush=True)

    # Keep the first enrollment record and omit its LTX data. Even if an operator
    # leaves bootstrap enabled on the next start, an established app must not reset.
    broken = scratch / "broken-replica" / APP / "sites-drop"
    broken.mkdir(parents=True)
    (broken / "enrollment").write_bytes((replica / APP / "sites-drop/enrollment").read_bytes())
    lost = scratch / "lost"
    with Guest(binary, scratch, lost, scratch / "broken-replica", CREW_DROP_BOOTSTRAP="1") as guest:
        guest.until(lambda: guest.status()["data_state"] == "failed", "missing replica rejection")
        code, _ = guest.request(PUBLIC_ROUTE)
        require(code == 503, f"missing replica served HTTP {code}")
        require(not any((lost / relative).exists() for relative in ("sites/private/live/data.db", "sites/project/sites.db")),
                "a failed restore published an empty database")
    print("PASS missing replica refused to seed or serve an established app", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, default=Path(__file__).resolve().parent / "build/pocketcontext-sites-drop-linux-amd64")
    args = parser.parse_args()
    binary = args.binary.resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="cd-", dir="/tmp") as root:
        check_manifest(binary, Path(root))
        check_trial(binary, Path(root))
        check(binary, Path(root))
