#!/usr/bin/env python3
"""Exercise the two binaries against a real Nginx and isolated loopback hosts."""

import argparse
import contextlib
import http.cookiejar
import http.server
import json
import os
import pathlib
import hashlib
import secrets
import sqlite3
import signal
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request


def free_ports(count):
    with contextlib.ExitStack() as stack:
        listeners = [stack.enter_context(socket.socket()) for _ in range(count)]
        for listener in listeners:
            listener.bind(("", 0))
        return [listener.getsockname()[1] for listener in listeners]


def wait_for(probe, label, timeout=55):
    end = time.monotonic() + timeout
    last_error = None
    while time.monotonic() < end:
        try:
            result = probe()
            if result:
                return result
        except (OSError, urllib.error.URLError) as error:
            last_error = error
        time.sleep(0.2)
    raise RuntimeError(f"{label}: {last_error or 'timeout'}")


def end_process(process):
    if process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=28)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()


def end_worker(process):
    # Bootstrap is a shell command. Signal its private process group to stop the
    # supervisor even when the shell has delegated to a child.
    try:
        os.killpg(process.pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    end_process(process)


def stop_nginx(worker, data, env):
    end = time.monotonic() + 8
    while True:
        result = subprocess.run([worker, "stop-nginx", "--data-dir", data], env=env, timeout=8, capture_output=True)
        if result.returncode == 0:
            return
        if time.monotonic() >= end:
            raise RuntimeError(result.stderr.decode(errors="replace"))
        time.sleep(0.2)


@contextlib.contextmanager
def diagnostic_logs(directory):
    try:
        yield
    except Exception:
        for path in sorted(directory.rglob("*.log")):
            if path.name == "access.log":
                continue
            with path.open("rb") as log:
                log.seek(max(0, path.stat().st_size - 2200))
                detail = log.read().decode(errors="replace").strip()
            if detail:
                print(f"{path.relative_to(directory)}\n{detail}", file=sys.stderr)
        raise


def fixture_session(data_dir):
    # Seed a temporary smoke-test database. No production authentication path is used here.
    token = secrets.token_urlsafe(32)
    with sqlite3.connect(data_dir / "master.db", timeout=5) as db:
        db.execute("INSERT INTO sessions(hash,expires,user_id) VALUES(?,?,?)",
                   (hashlib.sha256(token.encode()).hexdigest(), int(time.time()) + 3600, "owner"))
    return token


def capture_console(base, session, directory):
    from playwright.sync_api import expect, sync_playwright

    output = pathlib.Path(directory)
    output.mkdir(parents=True, exist_ok=True)
    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(headless=True)
        page = browser.new_page(viewport={"width": 1440, "height": 960})
        page.context.add_cookies([{"name": "ngp_session", "value": session, "url": base, "httpOnly": True}])
        page.goto(base, wait_until="domcontentloaded")
        expect(page.get_by_role("heading", name="运行总览")).to_be_visible()
        expect(page.get_by_role("link", name="联调代理", exact=True).first).to_be_visible()
        page.screenshot(path=output / "super-ngp-overview.png", animations="disabled")
        page.set_viewport_size({"width": 390, "height": 844})
        page.goto(base + "/#nodes", wait_until="domcontentloaded")
        expect(page.get_by_role("heading", name="机器管理")).to_be_visible()
        expect(page.get_by_role("button", name="worker-b", exact=True).first).to_be_visible()
        assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
        page.screenshot(path=output / "super-ngp-mobile.png", animations="disabled")
        browser.close()


class Upstream(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = ("super-ngp upstream " + self.path).encode()
        status = 503 if self.path == "/broken" else 200
        if getattr(self.server, "protected_health_test", False):
            if self.path == "/":
                status = 405  # The business root handles POST only.
            elif self.path == "/private/health":
                status = 401 if self.command == "GET" else 405
        self.send_response(status)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("X-Smoke-Upstream", str(self.server.server_port))
        self.end_headers()
        if self.command == "GET":
            self.wfile.write(body)

    do_HEAD = do_GET

    def log_message(self, *_):
        pass


def smoke(args):
    release = pathlib.Path(args.release_dir).resolve()
    master = release / "master-linux-amd64"
    worker = release / "worker-linux-amd64"
    upgrade = pathlib.Path(args.upgrade_worker).resolve()
    nginx = pathlib.Path(args.nginx).resolve()
    upgrade_version = subprocess.check_output([upgrade, "version"], text=True).strip()
    initial_version = subprocess.check_output([worker, "version"], text=True).strip()
    assert upgrade_version != initial_version, "upgrade must have a different compiled version"
    env = dict(os.environ, PATH=str(nginx.parent) + os.pathsep + os.environ["PATH"])
    master_port, listen, conflicting, ssl_port = free_ports(4)
    base = f"http://127.0.0.1:{master_port}"
    upstream = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Upstream)
    upstream_addr = f"127.0.0.1:{upstream.server_port}"
    threading.Thread(target=upstream.serve_forever, daemon=True).start()
    opener = urllib.request.build_opener(
        urllib.request.ProxyHandler({}),
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
    )
    session = ""

    def request(path, method="GET", data=None, headers=None, want=200):
        headers = dict(headers or {})
        if session:
            headers["Cookie"] = "ngp_session=" + session
        if data is not None and not isinstance(data, bytes):
            headers["Content-Type"] = "application/json"
            data = json.dumps(data).encode()
        req = urllib.request.Request(base + path, data=data, headers=headers, method=method)
        try:
            res = opener.open(req, timeout=33)
        except urllib.error.HTTPError as error:
            res = error
        with res:
            payload = res.read()
            if res.status != want:
                raise RuntimeError(f"{method} {path}: got {res.status}, expected {want}: {payload[:1200]!r}")
            if "application/json" in res.headers.get("Content-Type", ""):
                return json.loads(payload)
            return payload

    with tempfile.TemporaryDirectory(prefix="super-ngp-smoke-") as temp, contextlib.ExitStack() as stack:
        stack.callback(upstream.server_close)
        stack.callback(upstream.shutdown)
        root = pathlib.Path(temp)
        stack.enter_context(diagnostic_logs(root))
        def start_master():
            with (root / "master.log").open("ab") as log:
                instance = subprocess.Popen(
                    [master, "--data-dir", root / "master", "--listen", f"127.0.0.1:{master_port}",
                     "--public-url", base, "--artifacts-dir", release],
                    stdout=log, stderr=log, env=env,
                )
            stack.callback(end_process, instance)
            wait_for(lambda: request("/healthz") if instance.poll() is None else False, "Master startup")
            return instance

        controller = start_master()
        request("/api/nodes", want=401)
        session = fixture_session(root / "master")
        assert b"Super NGP" in request("/")

        def start_worker(name, address):
            node = request("/api/nodes", "POST", {"name": name, "address": address})
            home = root / name
            home.mkdir()
            # Extend the real join command with the sandbox address, to exercise its bootstrap download.
            command = node["linux_foreground_command"]
            assert command.count("--register-only") == 1, "Linux foreground join command changed"
            command = command.replace("--register-only", f"--bind-ip {address} --register-only", 1)
            with (home / "worker.log").open("wb") as log:
                p = subprocess.Popen(["bash", "-c", command], cwd=home, env=env, stdout=log, stderr=log, start_new_session=True)
            data = home / "super-ngp" / "data"
            stack.callback(lambda: subprocess.run([worker, "stop-nginx", "--data-dir", data], env=env, timeout=8, capture_output=True))
            stack.callback(end_worker, p)
            wait_for(lambda: (data / "identity.json").exists(), f"{name} enrollment")
            phases = ["[1/4]", "[2/4] 下载完成", "[3/4]", "[4/4] 进入前台调试"]
            wait_for(lambda: all(phase in (home / "worker.log").read_text() for phase in phases),
                     f"{name} interactive progress")
            request("/api/bootstrap/linux/amd64", headers={"Authorization": "Bearer " + node["token"]}, want=401)
            return node["id"], p, data

        def node_row(node):
            return next(row for row in request("/api/nodes") if row["id"] == node)

        def applied(node, revision):
            return node_row(node)["appliedRevision"] == revision

        def publish(node):
            return request(f"/api/nodes/{node}/publish", "POST", {})["revisions"][node]

        def proxy(address, port, path, expected=200):
            req = urllib.request.Request(f"http://{address}:{port}{path}", headers={"Host": "smoke.example.test"})
            try:
                response = opener.open(req, timeout=3)
            except urllib.error.HTTPError as error:
                response = error
            with response:
                body = response.read()
                assert response.status == expected, (path, response.status, body[:300])
                return body

        first, first_process, first_data = start_worker("worker-a", "127.0.0.2")
        second, _, _ = start_worker("worker-b", "127.0.0.3")
        service = request("/api/services", "POST", {
            "name": "联调代理", "domains": ["smoke.example.test"], "httpPort": listen, "httpsPort": 0,
            "enabled": True, "nodeIds": [first], "redirectHttps": False,
            "routes": [{"path": "/", "target": "http://" + upstream_addr, "webSocket": True}],
        })
        site_id = service["id"]
        rev1 = publish(first)
        wait_for(lambda: applied(first, rev1), "publish initial reverse proxy")
        assert proxy("127.0.0.2", listen, "/first") == b"super-ngp upstream /first"
        proxy("127.0.0.2", listen, "/broken", expected=503)
        entries = request(f"/api/nodes/{first}/logs?kind=access&service={site_id}&status=503")
        assert any(row["siteId"] == site_id and row["path"] == "/broken" for row in entries), entries
        wait_for(lambda: any(row["id"] == site_id and row["errors5xx"] >= 1 for row in request("/api/reports?group=service&range=1h")), "metrics rollup")
        node_report = next(row for row in request("/api/reports?group=node&range=1h") if row["id"] == first)
        assert node_report["requests"] >= 2 and node_report["errors5xx"] >= 1, node_report
        print("PASS enrollment, real Nginx publish, normalized logs and service reports", flush=True)
        if args.screenshots:
            capture_console(base, session, args.screenshots)
            print("PASS actual Chromium desktop and mobile console", flush=True)

        with socket.socket() as conflict:
            conflict.bind(("127.0.0.2", conflicting))
            conflict.listen()
            changed = request(f"/api/services/{site_id}", "PUT", dict(service, httpPort=conflicting))
            bad_revision = publish(first)
            wait_for(lambda: node_row(first)["attemptedRevision"] == bad_revision and node_row(first)["applyError"], "reject conflicting listener")
            assert applied(first, rev1)
            assert proxy("127.0.0.2", listen, "/still-running").endswith(b"/still-running")
        service = request(f"/api/services/{site_id}", "PUT", dict(service, draftVersion=changed["draftVersion"]))
        restored = request(f"/api/nodes/{first}/rollback", "POST", {"revision": rev1})["revision"]
        wait_for(lambda: applied(first, restored), "rollback")
        print("PASS conflicting release preserved live config and rollback produced a new revision", flush=True)

        end_process(controller)
        end_worker(first_process)
        stop_nginx(worker, first_data, env)
        with (root / "worker-restart.log").open("wb") as log:
            first_process = subprocess.Popen([worker, "run", "--data-dir", first_data], stdout=log, stderr=log, env=env, start_new_session=True)
        stack.callback(end_worker, first_process)
        assert wait_for(lambda: proxy("127.0.0.2", listen, "/offline"), "cold start with Master unavailable").endswith(b"/offline")
        controller = start_master()
        wait_for(lambda: applied(first, restored), "restore reporting after Master restart")
        print("PASS actual config on disk can restart Nginx without Master", flush=True)

        boundary = secrets.token_hex(20)
        parts = []
        for key, value in {"version": upgrade_version, "os": "linux", "arch": "amd64"}.items():
            parts.append(f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n'.encode())
        parts += [f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="worker"\r\nContent-Type: application/octet-stream\r\n\r\n'.encode(),
                  upgrade.read_bytes(), f"\r\n--{boundary}--\r\n".encode()]
        package = request("/api/releases", "POST", b"".join(parts), {"Content-Type": "multipart/form-data; boundary=" + boundary})
        request(f"/api/nodes/{first}/update", "POST", {"release_id": package["id"]})
        wait_for(lambda: node_row(first)["version"] == upgrade_version and node_row(first)["upgradeStatus"] == "applied", "signed upgrade")
        assert proxy("127.0.0.2", listen, "/upgraded").endswith(b"/upgraded")
        assert node_row(second)["version"] == initial_version
        print("PASS signed remote upgrade, actual version and proxy checked", flush=True)

        def create_certificate(serial):
            cert, key = root / f"cert-{serial}.pem", root / f"key-{serial}.pem"
            subprocess.run(["openssl", "req", "-new", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
                            "-nodes", "-days", "60", "-set_serial", str(serial), "-subj", "/CN=smoke.example.test",
                            "-addext", "subjectAltName=DNS:smoke.example.test", "-out", cert, "-keyout", key],
                           capture_output=True, check=True)
            return {"chainPem": cert.read_text(), "keyPem": key.read_text()}

        def presented_cert(address, pem):
            context = ssl.create_default_context(cadata=pem)
            with socket.create_connection((address, ssl_port), timeout=3) as conn:
                with context.wrap_socket(conn, server_hostname="smoke.example.test") as session:
                    return session.getpeercert()["serialNumber"]

        cert1 = create_certificate(10)
        cert = request("/api/certificates", "POST", dict(cert1, name="联调证书", domains=["smoke.example.test"]))
        cert_id = cert["id"]
        secure_service = dict(service, httpsPort=ssl_port, certificateId=cert_id)
        request(f"/api/services/{site_id}", "PUT", secure_service)
        tls_revision = publish(first)
        wait_for(lambda: applied(first, tls_revision), "publish HTTPS")
        assert presented_cert("127.0.0.2", cert1["chainPem"]) == "0A"
        cert2 = create_certificate(11)
        request(f"/api/certificates/{cert_id}", "PUT", cert2)
        wait_for(lambda: node_row(first)["appliedRevision"] > tls_revision, "certificate sync")
        assert presented_cert("127.0.0.2", cert2["chainPem"]) == "0B"
        checks = request(f"/api/certificates/{cert_id}/check", "POST", {})
        assert any(c["nodeId"] == first and c["ok"] for c in checks), checks
        print("PASS certificate replacement synced to Worker, actual SNI certificate changed", flush=True)

        if args.lifecycle_v13:
            def cert_deployment():
                return next(row for row in request(f"/api/certificates/{cert_id}/deployments") if row["nodeId"] == first)

            current = cert_deployment()
            assert current["state"] == "applied" and current["targetFingerprint"] == current["appliedFingerprint"], current
            obsolete = request(f"/api/nodes/{first}/rollback", "POST", {"revision": tls_revision})["revision"]
            wait_for(lambda: applied(first, obsolete), "rollback to prior certificate")
            assert presented_cert("127.0.0.2", cert1["chainPem"]) == "0A"
            assert cert_deployment()["state"] == "outdated"
            synced = request(f"/api/certificates/{cert_id}/sync", "POST", {})
            assert synced["updated"] == 1
            wait_for(lambda: applied(first, synced["revisions"][first]), "resync latest certificate without replacing routes")
            assert presented_cert("127.0.0.2", cert2["chainPem"]) == "0B"
            assert cert_deployment()["state"] == "applied"
            print("PASS actual rollback exposes outdated certificate; certificate-only resync updates TLS", flush=True)

        upstream.protected_health_test = args.migration_health
        transfer = request("/api/migrations", "POST", {"sourceId": first, "targetId": second, "allowLocalUpstreams": True})
        move_path = f"/api/migrations/{transfer['id']}"
        wait_for(lambda: applied(second, transfer["targetRevision"]), "apply migration on new Worker")
        if args.migration_health:
            request(move_path + "/verify", "POST", {}, want=409)
            request(move_path + "/commit", "POST", {}, want=409)
            previous = next(m for m in request("/api/migrations") if m["id"] == transfer["id"])
            assert previous["status"] == "staged" and "405" in previous["lastError"], previous
            request(move_path + "/health-checks", "PUT", {
                "probeVersion": previous["probeVersion"],
                "healthChecks": {site_id: {"method": "GET", "path": "/private/health", "expectedStatus": "200-299,401"}}
            })
        verified = request(move_path + "/verify", "POST", {})
        if args.migration_health:
            assert len(verified["probes"]) == 2, verified
            assert all("GET " in p and "/private/health" in p and "HTTP 401" in p for p in verified["probes"]), verified
            print("PASS protected migration: default HEAD rejected, edited GET verified on real HTTP and HTTPS Nginx listeners", flush=True)
        assert presented_cert("127.0.0.3", cert2["chainPem"]) == "0B"
        request(move_path + "/commit", "POST", {})
        actual = next(row for row in request("/api/services") if row["id"] == site_id)
        assert actual["nodeIds"] == [second], actual
        assert proxy("127.0.0.2", listen, "/before-dns").endswith(b"/before-dns")
        assert proxy("127.0.0.3", listen, "/after-dns").endswith(b"/after-dns")
        request(move_path + "/retire", "POST", {})
        wait_for(lambda: node_row(first)["appliedRevision"] == node_row(first)["desiredRevision"], "retire old node config")
        assert proxy("127.0.0.3", listen, "/new-only").endswith(b"/new-only")
        print("PASS verified dual-Worker migration, assignment, old-node drain and target traffic", flush=True)

        if args.routing_v11:
            routing_port = free_ports(1)[0]
            other = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Upstream)
            threading.Thread(target=other.serve_forever, daemon=True).start()
            stack.callback(other.server_close)
            stack.callback(other.shutdown)
            shared = request("/api/upstreams", "POST", {"name": "镜像共用", "scope": "shared", "algorithm": "round_robin", "servers": [{"address": upstream_addr}]})
            def local_server(port):
                return {"address": f"127.0.0.1:{port}"}

            scoped = request("/api/upstreams", "POST", {"name": "不同后端", "scope": "workers", "nodeIds": [first, second], "algorithm": "round_robin", "servers": [local_server(upstream.server_port)], "nodeServers": {second: [local_server(other.server_port)]}})
            static_paths = {}
            for node, name in [(first, "A"), (second, "B")]:
                directory = root / f"site-assets-{name}"
                directory.mkdir()
                (directory / "bundle.css").write_text(f"/* WORKER {name} */\n")
                (directory / "index.html").write_text(f"Worker {name} SPA\n")
                static_paths[node] = str(directory)
            mirror = request("/api/services", "POST", {
                "name": "镜像 Worker",
                "domains": ["routing.example.test"],
                "httpPort": routing_port,
                "enabled": True,
                "nodeIds": [first, second],
                "routes": [
                    {"path": "/", "upstreamId": shared["id"]},
                    {"path": "/dedicated/", "upstreamId": scoped["id"]},
                    {"path": "/assets/", "type": "static", "staticPaths": static_paths, "spaFallback": True},
                ],
            })
            revisions = request("/api/publish", "POST", {"nodeIds": [first, second]})["revisions"]
            wait_for(lambda: all(applied(node, revisions[node]) for node in [first, second]), "activate two worker-specific routing snapshots")

            def routed(address, path):
                query = urllib.request.Request(f"http://{address}:{routing_port}{path}", headers={"Host": "routing.example.test"})
                with opener.open(query, timeout=4) as response:
                    return response.read(), response.headers

            for address, expected_port, name in [("127.0.0.2", upstream.server_port, "A"), ("127.0.0.3", other.server_port, "B")]:
                assert routed(address, "/shared")[1]["X-Smoke-Upstream"] == str(upstream.server_port)
                assert routed(address, "/dedicated/request")[1]["X-Smoke-Upstream"] == str(expected_port)
                body, headers = routed(address, "/assets/bundle.css")
                assert headers["Content-Type"].startswith("text/css") and body == f"/* WORKER {name} */\n".encode()
                assert routed(address, "/assets/spa-nested")[0] == f"Worker {name} SPA\n".encode()

            request(f"/api/upstreams/{scoped['id']}", "PUT", dict(scoped, nodeIds=[first], nodeServers={}), want=409)
            routes = list(mirror["routes"])
            routes[2] = dict(routes[2], staticPaths=dict(static_paths, **{first: str(root / "missing-static")}))
            request(f"/api/services/{mirror['id']}", "PUT", dict(mirror, routes=routes))
            rejected = publish(first)
            wait_for(lambda: node_row(first)["attemptedRevision"] == rejected and node_row(first)["applyError"], "reject missing Worker directory")
            assert applied(first, revisions[first]) and routed("127.0.0.2", "/assets/bundle.css")[0] == b"/* WORKER A */\n"
            print("PASS shared and scoped backends, per-Worker static MIME/SPA, missing directory rollback", flush=True)

            if args.lifecycle_v13:
                mirror_path = f"/api/services/{mirror['id']}"
                request(mirror_path, "DELETE", want=409)
                retirement = f"/api/nodes/{first}/retirement"
                assert not request(retirement)["canRetire"]
                current_base = request(f"/api/services/{site_id}")
                current_base["routes"][0]["target"] = f"http://127.0.0.1:{free_ports(1)[0]}"
                request(f"/api/services/{site_id}", "PUT", current_base)
                removal = request(mirror_path + "/unpublish", "POST", {})["revisions"]
                wait_for(lambda: all(applied(node, rev) for node, rev in removal.items()), "both Workers acknowledge scoped unpublish")
                assert request(mirror_path + "/deployments")["canDelete"]
                assert proxy("127.0.0.3", listen, "/live-not-draft").endswith(b"/live-not-draft")
                request(mirror_path, "DELETE")
                request(f"/api/upstreams/{scoped['id']}", "DELETE")
                assert request(retirement)["canRetire"], request(retirement)
                former_token = json.loads((first_data / "identity.json").read_text())["Token"]
                request(f"/api/nodes/{first}/retire", "POST", {})
                assert node_row(first)["status"] == "retired"
                request("/api/worker/sync", "POST", {"nodeId": first}, {"Authorization": "Bearer " + former_token}, want=401)
                assert proxy("127.0.0.3", listen, "/retired-other-worker").endswith(b"/retired-other-worker")
                print("PASS live delete guard, scoped unpublish, draft preservation and Worker token retirement", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--release-dir", required=True)
    parser.add_argument("--upgrade-worker", required=True)
    parser.add_argument("--nginx", required=True)
    parser.add_argument("--screenshots", help="capture desktop and mobile views with an installed Playwright Chromium")
    parser.add_argument("--routing-v11", action="store_true", help="exercise shared/scoped upstreams and per-worker static roots")
    parser.add_argument("--migration-health", action="store_true", help="verify an authenticated health endpoint through both HTTP and HTTPS during migration")
    parser.add_argument("--lifecycle-v13", action="store_true", help="exercise certificate receipt and service/Worker retirement")
    config = parser.parse_args()
    if config.lifecycle_v13:
        config.routing_v11 = True
    smoke(config)
