"""Linux only. Usage: python3 scripts/bench_geo.py /path/to/nginx /path/to/*.geo"""
import http.client
import ipaddress
import pathlib
import socket
import statistics
import subprocess
import sys
import tempfile
import time


def measure(nginx, folder, geo):
    folder = pathlib.Path(folder)
    (folder / 'logs').mkdir()
    with socket.socket() as sock:
        sock.bind(('127.0.0.1', 0))
        port = sock.getsockname()[1]
    args = [nginx, '-p', str(folder) + '/', '-c', 'nginx.conf']
    rule = guard = ''
    if geo:
        data = pathlib.Path(geo).read_bytes()
        # Do not include arbitrary nginx directives in the benchmark.
        for line in data.splitlines():
            addr, action = line.split()
            if action != b'1;':
                raise ValueError("expected a native geo list")
            ipaddress.ip_network(addr.decode())
        sample = ipaddress.ip_network(data.split(b' ', 1)[0].decode()).network_address
        (folder / 'networks.geo').write_bytes(data)
        rule = 'geo $blocked { default 0; include networks.geo; }'
        guard = 'if ($blocked) { return 403; }'

    def write(number):
        (folder / 'nginx.conf').write_text(f"""
worker_processes 4;
daemon off;
pid nginx.pid;
events {{ worker_connections 1024; }}
http {{
    access_log off;
    set_real_ip_from 127.0.0.1;
    real_ip_header X-Real-IP;
    client_body_temp_path body; proxy_temp_path proxy;
    fastcgi_temp_path fastcgi; uwsgi_temp_path uwsgi; scgi_temp_path scgi;
    {rule}
    server {{ listen 127.0.0.1:{port}; {guard} return 200 'rev-{number}'; }}
}}
""")

    def wait(number):
        start = time.monotonic()
        while time.monotonic() - start < 15:
            http = http_client(port)
            try:
                http.request('GET', '/')
                if http.getresponse().read() == f'rev-{number}'.encode():
                    return
            except (OSError, ConnectionError):
                pass
            finally:
                http.close()
            time.sleep(.001)
        raise RuntimeError('new revision did not respond')

    def children():
        return pathlib.Path(f'/proc/{proc.pid}/task/{proc.pid}/children').read_text().split()

    def pss_mib(*extra):
        pss = 0
        for pid in [proc.pid, *children(), *extra]:
            try:
                lines = pathlib.Path(f'/proc/{pid}/smaps_rollup').read_text().splitlines()
            except (FileNotFoundError, ProcessLookupError):
                continue  # old generation or reload helper already exited
            for line in lines:
                if line.startswith('Pss:'):
                    pss += int(line.split()[1])
        return pss / 1024

    write(0)
    proc = subprocess.Popen(args)
    try:
        wait(0)
        if geo:
            client = http_client(port)
            client.request('GET', '/', headers={'X-Real-IP': str(sample)})
            assert client.getresponse().status == 403, sample
            client.close()
        tests, reloads, memory = [], [], []
        for i in range(1, 6):
            write(i)
            start = time.monotonic()
            subprocess.run(args + ['-t', '-q'], check=True)
            tests.append((time.monotonic() - start) * 1000)
            start = time.monotonic()
            subprocess.run(args + ['-s', 'reload'], check=True)
            wait(i)
            reloads.append((time.monotonic() - start) * 1000)
            for _ in range(200):
                time.sleep(.01)
                if len(children()) == 4:
                    break
            assert len(children()) == 4
            memory.append(pss_mib())
        # Sample a separate reload so reading smaps doesn't skew the timings.
        write(6)
        peak = memory[-1]
        with subprocess.Popen(args + ['-s', 'reload']) as helper:
            until = time.monotonic() + 2
            while time.monotonic() < until:
                peak = max(peak, pss_mib(helper.pid))
                time.sleep(.005)
            assert helper.wait(timeout=5) == 0
        wait(6)
        print(geo or 'baseline', 'median PSS MiB, test ms, reload ms, sampled peak MiB',
              *(round(statistics.median(x), 2) for x in (memory, tests, reloads)), round(peak, 2), flush=True)
    finally:
        proc.terminate()
        proc.wait(timeout=10)


def http_client(port):
    return http.client.HTTPConnection('127.0.0.1', port, timeout=1)


if __name__ == '__main__':
    for group in [None, *sys.argv[2:]]:
        with tempfile.TemporaryDirectory() as work:
            measure(sys.argv[1], work, group)
