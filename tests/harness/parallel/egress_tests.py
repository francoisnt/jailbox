from pathlib import Path
import sys
import subprocess
import unittest
import tempfile
from unittest.mock import Mock, patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import egress
import proxy_cases
from proxy_fixture import resolve, run_cases


class Network(unittest.TestCase):
    def test_proxy_memory_pressure(self):
        for tmp, shm in ((65536, 65536), (131072, 0), (120000, 12000), (65536, 65535)):
            case = Mock()
            case.run.return_value = (
                "Filesystem 1024-blocks Used Available Capacity Mounted on\n"
                f"tmpfs {tmp} 0 {tmp} 0% /tmp\n"
                f"shm {shm} 0 {shm} 0% /dev/shm\n"
            )
            if tmp + shm < 131072:
                with self.assertRaisesRegex(RuntimeError, "insufficient tmpfs"):
                    egress.prepare_pressure(case, "proxy")
                case.run.assert_called_once()
                continue
            last = egress.prepare_pressure(case, "proxy")
            writes = [call.args for call in case.run.call_args_list if "dd" in call.args]
            self.assertEqual(sum(int(args[-1].split("=")[1]) for args in writes), 65536)
            self.assertEqual(last[-1], "count=65536")
            for path, available in (("/tmp", tmp), ("/dev/shm", shm)):
                used = sum(
                    int(args[-1].split("=")[1])
                    for args in [*writes, last]
                    if args[-3].startswith(f"of={path}/")
                )
                self.assertLessEqual(used, available)

    def test_proxy_event_scope(self):
        parent = Path("/sys/fs/cgroup/user.slice/libpod-parent.slice")
        scope = parent / "libpod-abc.scope"
        for path in (scope, scope / "container", parent / "libpod-abc"):
            self.assertEqual(egress.enclosing_group(path, "abc"), parent)
        with self.assertRaisesRegex(RuntimeError, "cannot locate proxy"):
            egress.enclosing_group(scope, "other")

    def test_proxy_requires_new_kernel_oom_and_kill_and_exit_137(self):
        for oom, killed, status in ((2, 2, "137"), (2, 1, "137"), (1, 2, "137"), (2, 2, "1")):
            with (
                self.subTest(oom=oom, killed=killed, status=status),
                tempfile.TemporaryDirectory() as directory,
            ):
                events = Path(directory) / "memory.events"
                events.write_text("oom 1\noom_kill 1\n")
                case = Mock()

                def wait(*args, **kwargs):
                    events.write_text(f"oom {oom}\noom_kill {killed}\n")
                    return status

                case.run.side_effect = wait
                with (
                    patch.object(egress, "proxy_events", return_value=events),
                    patch.object(egress, "prepare_pressure", return_value=["dd"]),
                    patch.object(
                        subprocess, "run", return_value=subprocess.CompletedProcess([], 137)
                    ),
                ):
                    if (oom, killed, status) == (2, 2, "137"):
                        egress.exhaust_memory(case, "proxy")
                    else:
                        with self.assertRaisesRegex(RuntimeError, "proxy OOM kill"):
                            egress.exhaust_memory(case, "proxy")

    def test_listener(self):
        address = "10.240.1.2:8888"

        def check(*addresses):
            sockets = "".join(f"tcp 0 0 {addr} 0.0.0.0:* LISTEN\n" for addr in addresses)
            with patch.object(
                subprocess, "run", return_value=subprocess.CompletedProcess([], 0, sockets)
            ):
                egress.verify_listener("proxy", "http://" + address)

        check(address, "0.0.0.0:22")
        for listeners in ((), ("0.0.0.0:8888",), (address, "10.0.0.2:8888"), (address, ":::8888")):
            with self.subTest(listeners=listeners), self.assertRaises(RuntimeError):
                check(*listeners)

    def test_ssh_probes(self):
        replies = [
            (0, "", ""),
            (2, "", ""),
            (0, "", ""),
            (0, "", ""),
            (6, "", ""),
            (1, "", "Network is unreachable"),
            (0, "192.0.2.1", ""),
        ]

        def check(results, stopped=False):
            calls = [
                subprocess.CompletedProcess([], status, out, err) for status, out, err in results
            ]
            with patch.object(subprocess, "run", side_effect=calls) as run:
                egress.verify("config", "host", stopped=stopped)
                self.assertEqual(run.call_count, len(calls))

        check(replies)
        isolated = replies[:2] + replies[4:6]
        for status in (7, 28):
            check([*isolated, (status, "", "")], stopped=True)
        for status in (0, 6, 22, 255):
            with self.subTest(status=status), self.assertRaises(RuntimeError):
                check([*isolated, (status, "", "")], stopped=True)
        for index, reply in [
            (0, (127, "", "")),
            (1, (255, "", "")),
            (1, (0, "", "")),
            (2, (7, "", "")),
            (3, (1, "", "")),
            (4, (28, "", "")),
            (5, (1, "", "Connection refused")),
            (6, (22, "", "")),
        ]:
            with self.subTest(index=index, reply=reply), self.assertRaises(RuntimeError):
                check([*replies[:index], reply, *replies[index + 1 :]])

    def test_refusal_requires_reachability_and_health(self):
        row = next(row for row in proxy_cases.cases() if row.label == "HTTP deny.test")
        control = ([("deny.test", 80)], True)
        healthy = ([("example.com", 80)], True)
        refused = ([], False)

        def verify(*results):
            probe = Mock(side_effect=results)
            run_cases([row], probe, 8888, 8889, {})
            self.assertEqual([call.args[0] for call in probe.call_args_list], [8889, 8888, 8888])

        verify(control, refused, healthy)
        for results in (
            (refused, refused, healthy),
            (healthy, refused, healthy),
            (control, refused, refused),
            (control, control, healthy),
            (control, ([("deny.test", 80)], False), healthy),
        ):
            with self.subTest(results=results), self.assertRaises(AssertionError):
                verify(*results)
        for failure in (TimeoutError(), ConnectionRefusedError()):
            with self.assertRaises(type(failure)):
                verify(control, failure, healthy)

    def test_dns_miss_fails_the_fixture(self):
        dns = Mock()
        question = b"\x04deny\x04test\x00\x00\x01\x00\x01"
        dns.recvfrom.return_value = (bytes(12) + question, ("127.0.0.1", 5353))
        with self.assertRaisesRegex(AssertionError, "deny.test"):
            resolve(dns, {})
        dns.sendto.assert_not_called()
        resolve(dns, {"deny.test": "127.0.0.11"})
        self.assertEqual(dns.sendto.call_args.args[0][-4:], bytes([127, 0, 0, 11]))

    def test_explicit_http_port(self):
        rows = {row.label: row for row in proxy_cases.cases()}
        for name in ("example.com", "wild.test"):
            default = rows[name + " HTTP 80"]
            proxy_cases.check(default, [])
            proxy_cases.check(default, [(name, 80)])
            with self.assertRaises(AssertionError):
                proxy_cases.check(default, [("deny.test", 80)])
            for port in (443, 8111):
                with self.assertRaises(AssertionError):
                    proxy_cases.check(default, [(name, port)])
                with self.assertRaises(AssertionError):
                    proxy_cases.check(rows[f"{name} HTTP {port}"], [(name, port)])

    def test_connections_decide_hostile_cases(self):
        rows = {row.label: row for row in proxy_cases.cases()}
        for name in ("example.com", "wild.test"):
            pipeline = rows[name + " second request"]
            proxy_cases.check(pipeline, [(name, 80)])
            with self.assertRaises(AssertionError):
                proxy_cases.check(pipeline, [(name, 80), ("deny.test", 80)])
            with self.assertRaises(AssertionError):
                proxy_cases.check(rows[name + " slash"], [(name + "/deny.test", 8080)])

        limit = rows["wild.test inside domain"]
        contact = [("wild.test/x.wild.test", 8111)]
        with patch.dict(proxy_cases.KNOWN_LIMITS, {limit.label: contact[0]}):
            proxy_cases.check(limit, contact)
            for wrong in ([], [("deny.test", 8111)], contact + [("deny.test", 80)]):
                with self.assertRaises(AssertionError):
                    proxy_cases.check(limit, wrong)
        with patch.dict(proxy_cases.KNOWN_LIMITS, clear=True):
            with self.assertRaises(AssertionError):
                proxy_cases.check(limit, contact)
            proxy_cases.check(limit, [])


if __name__ == "__main__":
    unittest.main()
