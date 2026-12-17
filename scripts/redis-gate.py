#!/usr/bin/env python3
"""Check a local Subweb image against an isolated Redis 7 with synthetic links."""
import argparse
from contextlib import contextmanager
import hashlib
import os
from pathlib import Path
import re
import secrets
import signal
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]
REDIS = "redis:7-bookworm@sha256:6b645a37f49b0546582468706b32e71a8b7fbb5ba4583d0f9e27a8004716b738"
COUNT = 6144
SEED = """
local n=tonumber(ARGV[1])
local base=tonumber(ARGV[2])
for i=1,n do
 local k=string.format('demo%05d',i)
 local u='https://fixture.example/'..k
 if i%4==0 then redis.call('SET',k,u)
 else redis.call('SET',k,u,'PXAT',base+i) end
end
redis.call('SET','myurl:ignored','fixture')
redis.call('SET','other:fixture','fixture')
redis.call('SET','expired40','https://fixture.example/expired','PXAT',base-3700000)
return redis.call('DBSIZE')
"""


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


def diagnostic(tool, args, stderr):
    # Return fixed categories and bounded verifier coordinates only. In
    # particular, docker logs and compiler messages may contain the data.
    if tool == "go":
        location = re.search(r"(?:^|/)redis-verify\.go:[0-9]{1,8}(?::[0-9]{1,8})?: ", stderr, re.M)
        if location:
            prefix = location.group().lstrip("/")
            message = stderr[location.end():]
            for reason in ("undefined", "syntax error", "cannot use", "declared and not used",
                           "invalid operation", "too many arguments", "not enough arguments"):
                if message.startswith(reason):
                    return prefix + reason
            return prefix + "build error"
        for reason in ("module lookup disabled", "missing go.sum entry", "no required module provides package"):
            if reason in stderr:
                return reason
    if tool == "docker" and "logs" not in args:
        text = stderr.lower()
        for reason in ("No such container", "No such image", "Cannot connect to the Docker daemon",
                       "permission denied"):
            if reason.lower() in text:
                return reason
        if "is not running" in text or "is stopped" in text:
            return "container stopped"
        if any(term in text for term in ("cannot connect", "error during connect",
                                         "failed to connect to the docker", "docker.sock")):
            return "cannot connect"
        if "connection refused" in text:
            return "connection refused"
    return ""


def command(*args, check=True, timeout=60, env=None):
    tool = Path(args[0]).name
    try:
        result = subprocess.run(args, cwd=ROOT, capture_output=True, text=True, timeout=timeout,
                                errors="replace", env=env)
    except subprocess.TimeoutExpired:
        raise RuntimeError(f"{tool} timed out") from None
    except OSError:
        raise RuntimeError(f"{tool} could not start") from None
    if check and result.returncode:
        detail = diagnostic(tool, args, result.stderr)
        suffix = f": {detail}" if detail else ""
        raise RuntimeError(f"{tool} exited {result.returncode}{suffix}")
    return result


def local_endpoint(endpoint):
    require(endpoint.startswith("unix:///"), "a local Docker Unix socket is required")


def image_id(value):
    require(re.fullmatch("sha256:[0-9a-f]{64}", value), "expected a local image digest")
    return value


def local_docker():
    local_endpoint(os.environ.get("DOCKER_HOST", "unix:///"))
    context = command("docker", "context", "show").stdout.strip()
    local_endpoint(command("docker", "context", "inspect", context,
                           "-f", "{{.Endpoints.docker.Host}}").stdout.strip())

    def docker(*args, combine=False, timeout=60):
        result = command("docker", "--context", context, *args, timeout=timeout)
        return (result.stdout + (result.stderr if combine else "")).strip()
    return docker


@contextmanager
def container(docker, *args):
    # The only cleanup targets are identifiers returned by our own create.
    cid = docker("create", "--pull", "never", "--read-only", "--cap-drop", "ALL",
                 "--security-opt", "no-new-privileges", "--memory", "256m",
                 "--pids-limit", "64", "--cpus", "1", "--no-healthcheck",
                 "--user", f"{os.getuid()}:{os.getgid()}", *args)
    require(re.fullmatch("[0-9a-f]{64}", cid), "invalid container ID")
    try:
        docker("start", cid)
        yield cid
    finally:
        docker("container", "rm", "-f", "-v", cid)


def prepare(root):
    sec = root / "fixture"
    sec.mkdir(mode=0o700)
    (root / "target").mkdir(mode=0o700)
    command("go", "build", "-trimpath", "-o", root / "verify", "./scripts/testdata/redis-verify.go",
            env=dict(os.environ, GOPROXY="off", CGO_ENABLED="0"), timeout=180)
    password = secrets.token_hex(32)
    (sec / "auth").write_text(password)
    (sec / "wrong").write_text(secrets.token_hex(32))
    (sec / "seed.tsv").write_text("demo00000\thttps://fixture.example/demo00000\n")
    command("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
            "-subj", "/CN=redis.example.test", "-addext", "subjectAltName=IP:127.0.0.1",
            "-keyout", sec / "key.pem", "-out", sec / "cert.pem")
    (sec / "server.conf").write_text("""bind 127.0.0.1
port 6379
tls-port 6380
tls-cert-file /fixture/cert.pem
tls-key-file /fixture/key.pem
tls-ca-cert-file /fixture/cert.pem
tls-auth-clients no
save ""
appendonly no
dir /data
requirepass """ + password + "\n")
    return sec


def verify_stats(stats):
    require(stats["scan"] > 1 and stats["get"] == COUNT and
            stats["pexpiretime"] == COUNT and stats["auth"] >= 1, "unexpected Redis command counts")


def exercise(docker, root, server, image):
    sec = root / "fixture"
    db = root / "target"
    path = db / "subweb.db"

    def redis(*args, timeout=60):
        return docker("exec", server, "sh", "-ec",
                      'export REDISCLI_AUTH="$(cat /fixture/auth)"; exec redis-cli --raw "$@"',
                      "sh", *args, timeout=timeout)

    def stat(name):
        match = re.search(r"cmdstat_" + name + r":calls=([0-9]+)", redis("INFO", "commandstats"))
        return int(match.group(1)) if match else 0

    deadline = time.monotonic() + 20
    for attempt in range(50):
        if attempt:
            time.sleep(min(0.1, max(0, deadline - time.monotonic())))
        remaining = deadline - time.monotonic()
        require(remaining > 0, "Redis 7 not ready")
        try:
            reply = redis("PING", timeout=min(5, remaining))
        except RuntimeError as error:
            # redis-cli can exit 1 before the loopback socket is ready.
            # Propagate all other sanitized tool errors without retrying.
            if str(error) not in ("docker exited 1", "docker exited 1: connection refused"):
                raise
            continue
        if reply == "PONG":
            require(time.monotonic() <= deadline, "Redis 7 not ready")
            break
    else:
        raise RuntimeError("Redis 7 not ready")
    version = re.search(r"redis_version:([0-9.]+)", redis("INFO", "server"))
    require(version and version.group(1).startswith("7."), "Redis 7 not ready")
    require(docker("inspect", "-f", "{{.HostConfig.NetworkMode}}", server) == "none", "network mismatch")
    print("Redis", version.group(1), "network=none, CLI shares loopback, no published ports", flush=True)

    def client_args(*args, trust=True):
        mounts = ["-v", f"{db}:/data:rw"]
        for name in ("auth", "wrong", "cert.pem", "seed.tsv"):
            mounts += ["-v", f"{sec / name}:/fixture/{name}:ro"]
        if trust:
            mounts += ["-e", "SSL_CERT_FILE=/fixture/cert.pem"]
        return ["--network", "container:" + server, *mounts, image, "migrate-redis",
                "--target", "local", "--data-dir", "/data", *args]

    def result(cid, expected=""):
        status = int(docker("wait", cid))
        # Docker returns the client log on both stdout and stderr.
        logs = docker("logs", cid, combine=True)
        require(all((sec / name).read_text() not in logs for name in ("auth", "wrong")),
                "migration exposed fixture credentials")
        require((status == 0) == (not expected) and expected in logs,
                f"unexpected migration status {status}, expected {expected or 'success'}")
        return logs

    def migrate(*args, expected="", trust=True):
        with container(docker, *client_args(*args, trust=trust)) as cid:
            return result(cid, expected)

    def checksum():
        return hashlib.sha256(path.read_bytes()).digest()

    def verify(count):
        print(command(root / "verify", path, str(count), str(base)).stdout.strip(), flush=True)

    tls = ["--redis-addr", "rediss://127.0.0.1:6380", "--redis-password-file", "/fixture/auth"]
    plain = ["--redis-addr", "127.0.0.1:6379", "--redis-password-file", "/fixture/auth"]
    base = (int(redis("TIME").splitlines()[0]) + 3600) * 1000 + 137
    require("migrated 1/1" in migrate("--tsv", "/fixture/seed.tsv"), "sentinel import failed")
    verify(0)
    initial = checksum()
    migrate(*tls, expected="unknown authority", trust=False)
    migrate(*tls[:-1], "/fixture/wrong", expected="redis AUTH failed")
    require(checksum() == initial, "destination changed after failed authentication")
    print("Untrusted TLS and wrong AUTH rejected, destination unchanged.", flush=True)

    redis("EVAL", SEED, "0", str(COUNT), str(base))
    require(redis("EXISTS", "expired40") == "0" and int(redis("DBSIZE")) == COUNT + 2,
            "unexpected live key count")
    require(int(redis("PEXPIRETIME", "demo00001")) == base + 1, "seed expiry mismatch")
    migrate(*tls, "--strict", expected="not a valid short code")
    require(checksum() == initial, "destination changed after strict rejection")
    print("Expired key absent, strict SCAN rejected foreign namespace, destination unchanged.", flush=True)

    before = stat("get")
    with container(docker, *client_args(*tls)) as cid:
        for _ in range(50):
            done = stat("get") - before
            if done:
                break
            time.sleep(0.05)
        require(0 < done < COUNT, "no live migration window")
        docker("kill", "--signal=SIGTERM", cid)
        result(cid, "context canceled")
    require(checksum() == initial, "interrupted migration changed destination")
    verify(0)
    print("SIGTERM after", done, "GETs, canceled, target and existing record unchanged.", flush=True)

    start = {name: stat(name) for name in ("scan", "get", "pexpiretime", "auth")}
    retry = migrate(*tls)
    summary = f"migrated {COUNT}/{COUNT}"
    require(summary in retry and "skipped 2" in retry, "unexpected retry counts")
    delta = {name: stat(name) - value for name, value in start.items()}
    verify_stats(delta)
    print("TLS retry", summary, "skipped 2, stats including observer AUTH", delta, flush=True)
    verify(COUNT)
    require(summary in migrate(*plain), "idempotent retry counts")
    verify(COUNT)
    require(redis("SET", "demo00004", "https://fixture.example/conflict") == "OK", "conflict setup")
    migrate(*tls, expected="conflicts with migration")
    verify(COUNT)
    require(int(redis("DBSIZE")) == COUNT + 2 and int(redis("PEXPIRETIME", "demo00001")) == base + 1,
            "Redis source changed")
    print("Authenticated retry and conflict rejection preserved values, TTLs and indexes.", flush=True)


def run(image):
    docker = local_docker()
    app_id = image_id(docker("image", "inspect", "-f", "{{.Id}}", image))
    redis_id = image_id(docker("image", "inspect", "-f", "{{.Id}}", REDIS))
    print("Subweb", app_id, "Redis", redis_id, flush=True)
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="subweb-redis-") as directory:
        root = Path(directory)
        sec = prepare(root)
        with container(docker, "--network", "none", "--tmpfs", "/data:rw,noexec,nosuid,size=64m,mode=1777",
                       "-v", f"{sec}:/fixture:ro", "--entrypoint", "redis-server", redis_id,
                       "/fixture/server.conf") as server:
            exercise(docker, root, server, app_id)
    require(not root.exists(), "temporary fixture cleanup failed")
    print("Redis isolated gate PASS, test containers, database and certificates removed.")


def self_test():
    local_endpoint("unix:///var/run/docker.sock")
    image_id(REDIS.split("@")[1])
    valid = dict(scan=2, get=COUNT, pexpiretime=COUNT, auth=1)
    verify_stats(valid)
    for bad in (lambda: local_endpoint("tcp://example.test:2375"), lambda: image_id("redis:7"),
                lambda: verify_stats(dict(valid, scan=1)), lambda: verify_stats(dict(valid, get=0)),
                lambda: verify_stats(dict(valid, pexpiretime=COUNT - 1)), lambda: verify_stats(dict(valid, auth=0))):
        try:
            bad()
        except RuntimeError:
            continue
        raise RuntimeError("invalid gate input was accepted")
    print("Redis gate self-test passed")


def interrupt(*_):
    raise KeyboardInterrupt


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--self-test", action="store_true", help="offline checks without Docker")
    parser.add_argument("image", nargs="?", metavar="LOCAL_IMAGE")
    args = parser.parse_args()
    if args.self_test and not args.image:
        self_test()
    elif (not args.self_test and args.image and re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.:/@-]*", args.image)
          and "://" not in args.image):
        signal.signal(signal.SIGTERM, interrupt)
        run(args.image)
    else:
        parser.error("supply either --self-test or a local image name")
