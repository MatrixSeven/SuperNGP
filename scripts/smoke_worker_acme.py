#!/usr/bin/env python3
"""Run Master, two Nginx Workers and a local ACME CA in a private Linux namespace."""

import argparse
import contextlib
import hashlib
import http.cookiejar
import http.server
import json
import os
import pathlib
import secrets
import shlex
import socket
import ssl
import subprocess
import tempfile
import threading
import urllib.error
import urllib.request

from smoke import Upstream, diagnostic_logs, end_process, end_worker, free_ports, wait_for


def verify_namespace():
    mapping = pathlib.Path("/proc/self/uid_map").read_text().split()
    if (len(mapping) != 3 or mapping[0] != str(os.geteuid()) or mapping[0] == mapping[1]
            or mapping[2] != "1" or [name for _, name in socket.if_nameindex()] != ["lo"]):
        raise RuntimeError("execute this fixture with an isolated `unshare -Urn` user/network namespace")
    with socket.socket() as port:
        port.bind(("127.0.0.2", 80))


def smoke(args):
    verify_namespace()
    binaries = pathlib.Path(args.release_dir).resolve()
    worker = binaries / "worker-linux-amd64"
    master = binaries / "master-linux-amd64"
    master_port, dns_port, dns_management, acme_port, acme_management, tls_port = free_ports(6)
    origin = f"http://127.0.0.1:{master_port}"
    directory_url = f"https://127.0.0.1:{acme_port}/dir"
    domain = "worker-cert.example.test"
    ingress = ["127.0.0.2", "127.0.0.3"]
    password = secrets.token_urlsafe(24)
    api = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def request(path, method="GET", body=None):
        req = urllib.request.Request(origin + path, data=json.dumps(body).encode() if body is not None else None,
                                     headers={"Content-Type": "application/json"}, method=method)
        try:
            with api.open(req, timeout=30) as res:
                return json.load(res)
        except urllib.error.HTTPError as err:
            raise RuntimeError(f"{method} {path}: HTTP {err.code} {err.read(1600).decode(errors='replace')}") from err

    with tempfile.TemporaryDirectory(prefix="ngp-worker-acme-") as tmp, contextlib.ExitStack() as stack:
        root = pathlib.Path(tmp)
        stack.enter_context(diagnostic_logs(root))
        tempca = root / "acme-api.pem"
        tempkey = root / "acme-api.key"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes",
                        "-days", "1", "-subj", "/CN=127.0.0.1", "-addext", "subjectAltName=IP:127.0.0.1", "-keyout", tempkey, "-out", tempca],
                       check=True, capture_output=True)
        config = root / "pebble.json"
        config.write_text(json.dumps({"pebble": {
            "listenAddress": f"127.0.0.1:{acme_port}", "managementListenAddress": f"127.0.0.1:{acme_management}",
            "certificate": str(tempca), "privateKey": str(tempkey), "httpPort": 80, "tlsPort": tls_port, "keyAlgorithm": "ecdsa",
        }}))
        env = dict(os.environ, LEGO_CA_CERTIFICATES=str(tempca), NGP_ACME_STAGING_DIRECTORY=directory_url,
                   PEBBLE_VA_NOSLEEP="1", PEBBLE_AUTHZREUSE="0", PEBBLE_WFE_NONCEREJECT="0")
        nginx = root / "nginx"
        # Nginx sees UID 0 inside the one-UID test namespace; use that mapped
        # identity rather than the unmapped system uid in its default config.
        nginx.write_text('#!/bin/sh\ncase "$1" in -V|-v) exec '+shlex.quote(str(pathlib.Path(args.nginx).resolve()))+' "$@";; esac\n'
                         +'exec '+shlex.quote(str(pathlib.Path(args.nginx).resolve()))+' -g "user root root;" "$@"\n')
        nginx.chmod(0o700)

        def process(name, command, worker_process=False, extra_env=None):
            with (root / f"{name}.log").open("wb") as log:
                p = subprocess.Popen(command, cwd=root, env=extra_env or env, stdout=log, stderr=log,
                                     start_new_session=worker_process)
            stack.callback(end_worker if worker_process else end_process, p)
            return p

        process("resolver", [args.challtestsrv, "-http01=", "-https01=", "-tlsalpn01=", "-doh=", "-defaultIPv6=",
                             f"-dnsserver=127.0.0.1:{dns_port}", f"-management=127.0.0.1:{dns_management}",
                             "-defaultIPv4=" + ingress[0]])
        def register_domain():
            req = urllib.request.Request(f"http://127.0.0.1:{dns_management}/add-a", method="POST",
                                         data=json.dumps({"host": domain+".", "addresses": ingress}).encode(),
                                         headers={"Content-Type":"application/json"})
            with api.open(req, timeout=1) as res:
                return res.status == 200

        wait_for(register_domain, "isolated ACME authoritative fixture", 8)
        process("acme-ca", [args.pebble, "-config", config, "-dnsserver", f"127.0.0.1:{dns_port}"])
        ca = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPSHandler(context=ssl.create_default_context(cafile=tempca)))
        def ca_ready():
            with ca.open(directory_url, timeout=1) as res:
                return res.status == 200

        wait_for(ca_ready, "local ACME CA", 8)
        master_data = root / "master-data"
        master_env = dict(os.environ, SUPER_NGP_ADMIN_PASSWORD=password)
        process("master", [master, "--listen", f"127.0.0.1:{master_port}", "--public-url", origin,
                           "--data-dir", master_data, "--artifacts-dir", binaries], extra_env=master_env)
        wait_for(lambda: request("/healthz"), "Master startup", 8)
        request("/api/login", "POST", {"username": "admin", "password": password})

        nodes = {}
        for i, address in enumerate(ingress, start=1):
            data = root / f"worker-{i}-data"
            node = request("/api/nodes", "POST", {"name": f"ingress-{i}", "address": address})
            stack.callback(lambda d=data: subprocess.run([worker, "stop-nginx", "--data-dir", d], cwd=root, env=env, timeout=8, capture_output=True))
            process(f"worker-{i}", [worker, "join", "--data-dir", data, "--master", origin, "--token", node["token"],
                                    "--bind-ip", address, "--nginx", nginx], worker_process=True)
            nodes[node['id']] = (address, data)

        def capabilities_ready():
            return len([n for n in request("/api/nodes") if n["id"] in nodes and "acme-http01" in (n.get("capabilities") or [])]) == len(nodes)

        wait_for(capabilities_ready, "both Workers announce HTTP-01 capability", 25)
        upstream = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Upstream)
        threading.Thread(target=upstream.serve_forever, daemon=True).start()
        stack.callback(upstream.server_close)
        stack.callback(upstream.shutdown)
        site = request("/api/services", "POST", {"name": "worker ACME", "domains": [domain], "httpPort": 80,
                       "enabled": True, "nodeIds": list(nodes), "routes": [{"path":"/", "target": f"http://127.0.0.1:{upstream.server_port}"}]})
        cert = request(f"/api/services/{site['id']}/issue-certificate", "POST", {"email":"admin@example.test",
                        "staging":True, "httpsPort": tls_port, "redirectHttps":True})
        def state():
            return next(c for c in request("/api/certificates") if c["id"] == cert["id"])

        def is_issued():
            current = state()
            if current["status"] == "failed" or current.get("autoPublish") == "failed":
                raise RuntimeError(f"certificate failed: {current.get('lastError')} {current.get('autoPublishError')}")
            return current if current["status"] == "issued" and current.get("autoPublish") == "published" else False

        initial = wait_for(is_issued, "Worker ACME issuance and automatic publish", 120)
        assert initial["issuerWorkerId"] in nodes
        def read_leaf(addr):
            # Pebble's private root is isolated to this fixture. This diagnostic
            # reads a public leaf only, with the same SNI as production traffic.
            ssl_context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
            ssl_context.check_hostname = False
            ssl_context.verify_mode = ssl.CERT_NONE
            with socket.create_connection((addr, tls_port), timeout=2) as conn:
                with ssl_context.wrap_socket(conn, server_hostname=domain) as live:
                    return live.getpeercert(binary_form=True)

        def applied_leaf(previous=None):
            left, right = (read_leaf(address) for address in ingress)
            return left if left and left == right and left != previous else False

        first = wait_for(applied_leaf, "identical issued leaf live on both Workers", 40)
        signer = nodes[initial["issuerWorkerId"]][1]
        assert list(signer.rglob("key.der")), "ACME account key was not kept on signing Worker"
        assert not (master_data / "acme").exists(), "Master executed HTTP-01 order"
        policy = request(f"/api/services/{site['id']}/ip-access", "PUT", {
            "policy": {"mode": "allow", "addresses": ["192.0.2.19"]}, "publish": True,
        })
        def access_applied():
            return all(n["appliedRevision"] == policy["revisions"][n["id"]] for n in request("/api/nodes"))
        wait_for(access_applied, "all Workers applied site allowlist", 40)
        blocked = urllib.request.Request(f"http://{ingress[0]}/", headers={"Host": domain})
        try:
            api.open(blocked, timeout=3).close()
        except urllib.error.HTTPError as err:
            assert err.code == 403, err.code
            err.close()
        else:
            raise AssertionError("site allowlist did not block ordinary traffic")
        request(f"/api/certificates/{cert['id']}/renew", "POST", {})
        wait_for(is_issued, "renew via assigned Worker", 120)
        second = wait_for(lambda: applied_leaf(first), "new live TLS leaf on both nodes without manual publish", 50)
        assert first != second
        receipt = f"/api/certificates/{cert['id']}"
        fingerprint = hashlib.sha256(second).hexdigest()
        def confirmed():
            reports = request(receipt + "/deployments")
            return len(reports) == len(nodes) and all(r["state"] == "applied" and r["appliedFingerprint"] == fingerprint for r in reports)
        wait_for(confirmed, "applied report matches both local TLS endpoints", 25)
        checks = request(receipt + "/check", "POST", {})
        assert len(checks) == len(nodes) and all(c["scope"] == "node" and c["ok"] and
               c["fingerprint"] == fingerprint and c.get("issuer") for c in checks)
        print("PASS real HTTP-01 renewal through a protected site and automatic TLS switch on both Workers", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--release-dir", required=True)
    parser.add_argument("--pebble", required=True)
    parser.add_argument("--challtestsrv", required=True)
    parser.add_argument("--nginx", required=True)
    smoke(parser.parse_args())
