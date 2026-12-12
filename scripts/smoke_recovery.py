#!/usr/bin/env python3
"""Check recovery from an online backup with an already-running Nginx Worker."""

import argparse
import contextlib
import http.cookiejar
import http.server
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import tempfile
import threading
import urllib.error
import urllib.request

from smoke import Upstream, end_process, end_worker, fixture_session, free_ports, stop_nginx, wait_for


def smoke(args):
    release = Path(args.release_dir).resolve()
    master = release / "master-linux-amd64"
    worker = release / "worker-linux-amd64"
    master_port, http_port = free_ports(2)
    origin = f"http://127.0.0.1:{master_port}"
    env = os.environ.copy()
    opener = urllib.request.build_opener(
        urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
    )
    session = ""

    def request(path, method="GET", data=None, status=200):
        headers = {"Content-Type": "application/json"}
        if session:
            headers["Cookie"] = "ngp_session=" + session
        req = urllib.request.Request(origin + path, method=method,
                                     data=json.dumps(data).encode() if data is not None else None,
                                     headers=headers)
        try:
            result = opener.open(req, timeout=5)
        except urllib.error.HTTPError as error:
            result = error
        with result:
            assert result.status == status, (method, path, result.status)
            return json.load(result)

    def proxy():
        req = urllib.request.Request(f"http://127.0.0.2:{http_port}/probe", headers={"Host": "restore.example.test"})
        with opener.open(req, timeout=4) as result:
            return result.read()

    with tempfile.TemporaryDirectory(prefix="ngp-recovery-") as tmp, contextlib.ExitStack() as stack:
        root = Path(tmp)
        upstream = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Upstream)
        threading.Thread(target=upstream.serve_forever, daemon=True).start()
        stack.callback(upstream.server_close)
        stack.callback(upstream.shutdown)
        backend = f"http://127.0.0.1:{upstream.server_port}"

        def start_master(data, *extra):
            process = subprocess.Popen(
                [master, "--data-dir", data, "--listen", f"127.0.0.1:{master_port}",
                 "--public-url", origin, "--artifacts-dir", release, *extra], env=env
            )
            stack.callback(end_process, process)
            wait_for(lambda: request("/readyz"), "Master readiness")
            return process

        original = root / "master"
        restored = root / "restored"
        controller = start_master(original)
        session = fixture_session(original)
        node = request("/api/nodes", "POST", {"name": "Recovery worker", "address": "127.0.0.2"})
        data = root / "worker"
        logs = root / "logs"
        runner = subprocess.Popen(
            [worker, "join", "--data-dir", data, "--master", origin, "--token", node["token"], "--allow-http",
             "--bind-ip", "127.0.0.2", "--logs-dir", logs, "--nginx", Path(args.nginx).resolve()],
            start_new_session=True, env=env,
        )
        stack.callback(lambda: stop_nginx(worker, data, env) if (data / "identity.json").exists() else None)
        stack.callback(end_worker, runner)
        wait_for(lambda: (data / "identity.json").exists(), "Worker enrollment")
        node_path = f"/api/nodes/{node['id']}"

        def row():
            return next(item for item in request("/api/nodes") if item["id"] == node["id"])

        def publish():
            rev = request(node_path + "/publish", "POST", {})["revisions"][node["id"]]
            wait_for(lambda: row()["appliedRevision"] == rev, "Worker applied revision")
            return rev

        site = request("/api/services", "POST", {
            "name": "Restore example", "enabled": True, "domains": ["restore.example.test"],
            "httpPort": http_port, "nodeIds": [node["id"]], "routes": [{"path": "/", "target": backend}],
        })
        site_path = f"/api/services/{site['id']}"
        before = publish()
        assert proxy() == b"super-ngp upstream /probe"
        wait_for(lambda: (logs / "access.log").exists() and "/probe" in (logs / "access.log").read_text(),
                 "custom Worker access log")
        subprocess.run([master, "backup", "--data-dir", original, "--output", restored], check=True, env=env)
        request(site_path, "PUT", dict(request(site_path), routes=[{"path": "/", "target": backend + "/after/"}]))
        after = publish()
        assert after > before and proxy() == b"super-ngp upstream /after/probe"
        end_process(controller)
        start_master(restored, "--restore-id", "smoke-recovery")
        request("/api/session", status=401)
        session = fixture_session(restored)
        observed = wait_for(lambda: row()["recovery"] if row()["recovery"]["state"] == "observed" else False,
                            "Worker observes backup mismatch")
        assert observed["reportedApplied"] == after and observed["durableWatermark"]
        assert proxy() == b"super-ngp upstream /after/probe"
        request(node_path + "/recover", "POST", {"restoreId": observed["restoreId"], "highWater": observed["highWater"]})
        wait_for(lambda: row()["recovery"]["state"] == "complete", "confirmed recovery")
        recovered = row()["appliedRevision"]
        assert recovered > after and proxy() == b"super-ngp upstream /probe"
        request(site_path, "PUT", dict(request(site_path), routes=[{"path": "/", "target": backend + "/draft/"}]))
        reapplied = request(node_path + "/reapply", "POST", {})["revision"]
        wait_for(lambda: row()["appliedRevision"] == reapplied, "forced reapply")
        assert reapplied > recovered and proxy() == b"super-ngp upstream /probe"
        assert request("/api/services")[0]["routes"][0]["target"].endswith("/draft/")
        # After switching the data directory a fresh backup must include new records.
        snapshot = root / "restored-backup"
        subprocess.run([master, "backup", "--data-dir", restored, "--output", snapshot], check=True, env=env)
        with sqlite3.connect(snapshot / "master.db") as db:
            body, = db.execute("SELECT body FROM objects WHERE kind='site' AND id=?", (site["id"],)).fetchone()
            assert json.loads(body)["routes"][0]["target"].endswith("/draft/")
        print("PASS online backup, restored Master reconciliation, Nginx continuity, force reapply and custom logs", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--release-dir", required=True)
    parser.add_argument("--nginx", required=True)
    smoke(parser.parse_args())
