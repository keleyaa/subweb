#!/usr/bin/env python3
"""Run a five-minute Subweb HTTP soak with a local image and synthetic input."""
import argparse
import concurrent.futures
import http.client
import json
import os
import re
import subprocess
import threading
import time
import urllib.parse

WORKERS = 4
DURATION = 300
ORIGIN = "https://studio.example.test"
REQUEST = "/sub?" + urllib.parse.urlencode({
    "url": "ss://YWVzLTEyOC1nY206ZXhhbXBsZQ@node.example.test:443#fixture",
    "target": "singbox", "list": "true", "strict": "1",
})
SETTINGS = (
    "APP_DOMAIN=studio.example.test", "LISTEN_ADDR=0.0.0.0:8080",
    "API_DOMAIN=api.example.test", "API_URL=https://api.example.test",
    "SHORT_LINKS_ENABLED=false", "MANAGED_SUBSCRIPTIONS_ENABLED=false",
    "CONVERSION_RATE_LIMIT=600", "CONVERSION_MAX_CONCURRENCY=4",
    "CONVERSION_MAX_CONCURRENCY_PER_IP=4",
)


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def loopback_port(binding):
    match = re.fullmatch(r"127\.0\.0\.1:([0-9]{1,5})", binding)
    require(match and 0 < int(match[1]) <= 65535, "expected exactly one loopback port")
    return int(match[1])


def validate(value, inspect, origin):
    require(origin == ORIGIN, "unexpected CORS origin")
    if inspect:
        counts = value["inputNodes"], value["outputNodes"], value["protocolCounts"]["ss"]
        require(counts == (1, 1, 1), "unexpected inspection counts")
    else:
        nodes = value["outbounds"]
        require(len(nodes) == 1 and nodes[0]["type"] == "shadowsocks"
                and nodes[0]["server"] == "node.example.test", "unexpected conversion")


def get(port, path):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=8)
    try:
        conn.request("GET", path, headers={"Host": "api.example.test", "Origin": ORIGIN})
        response = conn.getresponse()
        require(response.status == 200, f"HTTP status {response.status}")
        body = response.read()
        if path == "/readyz":
            require(body.strip() == b"ready", "readiness failed")
        else:
            validate(json.loads(body), path.endswith("&inspect=1"),
                     response.getheader("Access-Control-Allow-Origin"))
    finally:
        conn.close()


def soak(port):
    deadline = time.monotonic() + 10
    while True:
        try:
            get(port, "/readyz")
            break
        except (OSError, http.client.HTTPException):
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.2)
    paths = (REQUEST, REQUEST + "&inspect=1")
    for path in paths:
        get(port, path)
    print("Warmup and CORS passed, 1 CPU, 1 GiB, 256 PIDs, synthetic inline URI", flush=True)
    stop = threading.Event()
    start = time.monotonic()
    end = start + DURATION

    def worker(index):
        counts = [0, 0]
        tick = start
        try:
            while time.monotonic() < end and not stop.is_set():
                # Four requests per tick, with one inspection rotating among workers.
                inspect = (sum(counts) + index) % 4 == 3
                get(port, paths[inspect])
                counts[inspect] += 1
                tick += 0.5
                stop.wait(max(0, min(end, tick) - time.monotonic()))
        except Exception:
            stop.set()
            raise
        return counts

    with concurrent.futures.ThreadPoolExecutor(max_workers=WORKERS) as pool:
        tasks = [pool.submit(worker, i) for i in range(WORKERS)]
        try:
            for second in range(60, DURATION + 1, 60):
                if stop.wait(max(0, start + second - time.monotonic())):
                    break
                get(port, "/readyz")
                print(f"elapsed={time.monotonic() - start:.2f}s readiness OK", flush=True)
            results = [task.result() for task in tasks]
        finally:
            stop.set()
    duration = time.monotonic() - start
    converted, inspected = map(sum, zip(*results))
    require(duration >= DURATION and converted >= 1000 and inspected > 0, "insufficient load")
    return f"duration={duration:.2f}s workers={WORKERS} conversions={converted} inspections={inspected}"


def docker(*args):
    return subprocess.check_output(["docker", *args], text=True, timeout=30).strip()


def run(image):
    require(os.environ.get("DOCKER_HOST", "unix:///").startswith("unix:///"),
            "a local Docker socket is required")
    context = docker("context", "show")
    endpoint = docker("context", "inspect", context, "-f", "{{.Endpoints.docker.Host}}")
    require(endpoint.startswith("unix:///"), "a local Docker context is required")

    def local(*args):
        return docker("--context", context, *args)

    cid = local("create", "--pull", "never", "--read-only", "--cap-drop", "ALL",
                "--security-opt", "no-new-privileges", "--pids-limit", "256",
                "--memory", "1g", "--cpus", "1", "--log-driver", "none",
                "-p", "127.0.0.1::8080", *[v for setting in SETTINGS for v in ("-e", setting)], image)
    require(re.fullmatch("[a-f0-9]{64}", cid), "invalid container ID")
    try:
        print("image", local("inspect", "-f", "{{.Image}}", cid), flush=True)
        local("start", cid)
        result = soak(loopback_port(local("port", cid, "8080/tcp")))
        local("stop", "--time", "8", cid)
        state = local("inspect", "-f", "{{.State.ExitCode}} {{.State.OOMKilled}} {{.RestartCount}}", cid)
        print("exit OOMKilled restarts", state, flush=True)
        require(state == "0 false 0", "unexpected container state")
    finally:
        local("container", "rm", "-f", "-v", cid)
    print(f"HTTP PASS {result} errors=0")


def self_test():
    require(loopback_port("127.0.0.1:8080") == 8080, "port parsing failed")
    sample = {"outbounds": [{"type": "shadowsocks", "server": "node.example.test"}]}
    counts = {"inputNodes": 1, "outputNodes": 1, "protocolCounts": {"ss": 1}}
    validate(sample, False, ORIGIN)
    validate(counts, True, ORIGIN)
    for broken in (lambda: loopback_port("0.0.0.0:8080"),
                   lambda: loopback_port("127.0.0.1:65536"),
                   lambda: validate(sample, False, "*"),
                   lambda: validate({"outbounds": []}, False, ORIGIN),
                   lambda: validate(dict(counts, outputNodes=0), True, ORIGIN)):
        try:
            broken()
        except RuntimeError:
            continue
        raise RuntimeError("invalid fixture was accepted")
    print("HTTP gate self-test passed")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--self-test", action="store_true", help="offline checks without Docker")
    parser.add_argument("image", nargs="?", metavar="LOCAL_IMAGE")
    args = parser.parse_args()
    if args.self_test and not args.image:
        self_test()
    elif not args.self_test and args.image and re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.:/@-]*", args.image) and "://" not in args.image:
        run(args.image)
    else:
        parser.error("supply either --self-test or a local image name")
