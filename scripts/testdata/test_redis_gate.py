"""Exercise the real Redis gate code without a daemon, network or credentials."""
from pathlib import Path
import runpy
import subprocess
import unittest
from unittest.mock import Mock, call, patch

GATE = runpy.run_path(str(Path(__file__).resolve().parents[1] / "redis-gate.py"))


class RedisReadiness(unittest.TestCase):
    def check_attempts(self, replies, ready):
        ping = Mock(side_effect=replies)
        info = Mock(side_effect=RuntimeError("INFO failed after readiness"))

        def docker(*args, timeout=60):
            self.assertEqual(args[:2], ("exec", "fixture"))
            if args[-1] == "PING":
                return ping()
            self.assertEqual(args[-2:], ("INFO", "server"))
            return info()

        message = "^INFO failed after readiness$" if ready else "^Redis 7 not ready$"
        with patch("time.sleep") as sleep, self.assertRaisesRegex(RuntimeError, message):
            GATE["exercise"](docker, Path("unused"), "fixture", "image")
        self.assertEqual(ping.call_count, len(replies))
        self.assertEqual(info.call_count, int(ready))
        self.assertEqual(sleep.call_args_list, [call(0.1)] * (len(replies) - 1))

    def test_delayed_start(self):
        for n in (0, 1, 4, 49):
            with self.subTest(failures=n):
                self.check_attempts([RuntimeError("docker exited 1")] * n + ["PONG"], True)
        self.check_attempts(["LOADING", "", "PONG"], True)
        self.check_attempts([RuntimeError("docker exited 1: connection refused"), "PONG"], True)

    def test_timeout(self):
        for failure in ("LOADING", RuntimeError("docker exited 1")):
            with self.subTest(failure=failure):
                self.check_attempts([failure] * 50, False)


    def test_docker_failures_are_terminal(self):
        for category in ("docker timed out", "docker could not start", "docker exited 125",
                         "docker exited 1: No such container", "docker exited 1: cannot connect",
                         "docker exited 1: Cannot connect to the Docker daemon",
                         "docker exited 1: permission denied", "docker exited 1: container stopped"):
            with self.subTest(category=category), patch("time.sleep") as sleep:
                docker = Mock(side_effect=RuntimeError(category))
                with self.assertRaises(RuntimeError) as failure:
                    GATE["exercise"](docker, Path("unused"), "fixture", "image")
                self.assertEqual(str(failure.exception), category)
                self.assertEqual(docker.call_count, 1)
                sleep.assert_not_called()

    def test_ping_budget(self):
        clock = 0.0
        limits = []

        def docker(*args, timeout=60):
            nonlocal clock
            self.assertEqual(args[-1], "PING")
            limits.append(timeout)
            clock += timeout
            return "LOADING"

        def delay(seconds):
            nonlocal clock
            clock += seconds

        with patch("time.sleep", side_effect=delay), patch("time.monotonic", side_effect=lambda: clock):
            with self.assertRaisesRegex(RuntimeError, "^Redis 7 not ready$"):
                GATE["exercise"](docker, Path("unused"), "fixture", "image")
        self.assertGreater(len(limits), 1)
        self.assertTrue(all(0 < limit <= 5 for limit in limits))
        self.assertLessEqual(clock, 20)
        self.assertLess(limits[-1], limits[0])


class CommandDiagnostics(unittest.TestCase):
    def test_sanitized_errors(self):
        private = "rediss://user:credential@example.test/fixture"
        for command, stderr, detail in (
                (("go", "build"), f"/tmp/private/redis-verify.go:28:7: undefined: {private}\n",
                 "redis-verify.go:28:7: undefined"),
                (("go", "build"), f"scripts/testdata/redis-verify.go:3: syntax error: {private}",
                 "redis-verify.go:3: syntax error"),
                (("go", "build"), f"go: {private} module lookup disabled by GOPROXY=off",
                 "module lookup disabled"),
                (("docker", "exec"), f"Error: No such container: {private}", "No such container"),
                (("docker", "exec"), f"Container {private} is not running", "container stopped"),
                (("docker", "exec"), f"Cannot connect to the Docker daemon {private}: connection refused",
                 "Cannot connect to the Docker daemon"),
                (("docker", "exec"), f"failed to connect to the docker API {private}: connection refused",
                 "cannot connect"),
                (("docker", "exec"), f"redis-cli {private}: Connection refused", "connection refused"),
                (("docker", "logs"), f"redis-verify.go:28:7: undefined: {private}", "docker exited 1")):
            with self.subTest(command=command):
                result = subprocess.CompletedProcess([], 1, stdout=private, stderr=stderr)
                with patch("subprocess.run", return_value=result), self.assertRaises(RuntimeError) as failure:
                    GATE["command"](*command, private)
                message = str(failure.exception)
                self.assertIn(detail, message)
                self.assertNotRegex(message, "private|user|credential|example|rediss|fixture")
                if "logs" in command:
                    self.assertNotIn("redis-verify", message)

    def test_timeout_and_missing_tool(self):
        private = "private-argument"
        for err in (subprocess.TimeoutExpired(["go", private], 2), OSError(private)):
            with self.subTest(error=type(err)), patch("subprocess.run", side_effect=err):
                with self.assertRaises(RuntimeError) as failure:
                    GATE["command"]("go", "build", private)
                self.assertNotIn(private, str(failure.exception))
                self.assertIn("go", str(failure.exception))


if __name__ == "__main__":
    unittest.main()
