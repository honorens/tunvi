"""Unit tests for Docker Caddy site management; only Docker is mocked."""

import contextlib
import fcntl
import io
import json
import os
from pathlib import Path
import stat
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from caddy import sites


HOST = "xn--bcher-kva.example"
OTHER = "*.elsewhere.example"
SITE = b"first private site"
UPDATE = b"updated private site"
PRIVATE = "must-not-appear-in-diagnostics"


def response(body):
    return {"handler": "static_response", "body": body}


def route(host, *handlers):
    return {"match": [{"host": [host]}], "terminal": True,
            "handle": [{"handler": "subroute", "routes": [{"handle": list(handlers)}]}]}


class SitesTest(unittest.TestCase):
    def setUp(self):
        # A sticky, world-writable system temp directory is deliberately not
        # trusted by the helper. Exercise the real ownership checks as this uid.
        temp = tempfile.TemporaryDirectory(dir=Path.home().resolve())
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.sites = self.root / "sites"
        self.sites.mkdir()
        self.target = self.sites / (HOST + ".caddy")
        self.config = self.root / "proxy.json"
        self.config_data = {"container": "edge", "network": "shared",
                            "config": "/etc/caddy/Caddyfile", "sites": str(self.sites)}
        self.write_config()
        self.expected = self.root / "expected"
        self.expected.write_bytes(SITE)
        self.new = self.root / "new"
        self.new.write_bytes(UPDATE)
        self.baseline = [route(OTHER, response("other")), {"handle": [response("fallback")]}]
        self.mounts = [{"Type": "bind", "Source": str(self.root), "Destination": "/etc/caddy"}]
        self.endpoints = {"edge-id": self.container("edge")}
        self.imports_site = True
        self.attached = True
        self.extra_route = None
        self.shadow = False
        self.other_changes = False
        self.fail_validate = False
        self.fail_reload = None
        self.change_live_on_validate = False
        self.calls = []
        self.live = self.disk()
        docker = patch.object(sites.subprocess, "run", side_effect=self.docker)
        docker.start()
        self.addCleanup(docker.stop)

    def write_config(self):
        self.config.write_text(json.dumps(self.config_data))

    def container(self, name, *, aliases=(), labels=None):
        return {"Name": "/" + name, "Mounts": self.mounts, "Config": {"Labels": labels},
                "NetworkSettings": {"Networks": {"shared": {"NetworkID": "network-id",
                                                            "Aliases": list(aliases)}}}}

    def disk(self):
        routes = list(self.baseline)
        if self.target.exists() and self.imports_site:
            entry = route(HOST, response(self.target.read_text()))
            routes.insert(len(routes) if self.shadow else 0, entry)
            if self.extra_route:
                routes.insert(1, self.extra_route)
            if self.other_changes:
                routes[1] = route(OTHER, response("unrelated change"))
        return {"apps": {"http": {"servers": {"srv0": {"listen": [":443"],
                                                      "routes": routes}}}}}

    def docker(self, command, **kwargs):
        self.assertEqual(command[0], "docker")
        self.assertIs(kwargs["stderr"], subprocess.DEVNULL)
        unlocked = os.open(self.sites, os.O_RDONLY | os.O_DIRECTORY)
        try:
            with self.assertRaises(BlockingIOError):
                fcntl.flock(unlocked, fcntl.LOCK_EX | fcntl.LOCK_NB)
        finally:
            os.close(unlocked)
        self.calls.append(tuple(command[1:]))
        if command[1:3] == ["container", "inspect"]:
            if command[-1] == "edge":
                result = self.container("edge")
                if not self.attached:
                    result["NetworkSettings"]["Networks"] = {}
                return SimpleNamespace(stdout=json.dumps([result]).encode())
            return SimpleNamespace(stdout=json.dumps([self.endpoints[command[-1]]]).encode())
        if command[1:3] == ["network", "inspect"]:
            return SimpleNamespace(stdout=json.dumps([{
                "Id": "network-id",
                "Containers": {key: {"Name": endpoint["Name"][1:]}
                               for key, endpoint in self.endpoints.items()},
            }]).encode())
        self.assertEqual(command[1:3], ["exec", "edge"])
        tool = command[3:]
        failure = subprocess.CalledProcessError(1, command, stderr=PRIVATE)
        if tool == ["test", "-d", "/etc/caddy/sites"]:
            return SimpleNamespace(stdout=b"")
        if tool == ["wget", "-qO-", "http://127.0.0.1:2019/config/"]:
            return SimpleNamespace(stdout=json.dumps(self.live, sort_keys=True).encode())
        self.assertEqual(tool[0], "caddy")
        self.assertEqual(tool[2:6], ["--adapter", "caddyfile", "--config", "/etc/caddy/Caddyfile"])
        if tool[1] == "adapt":
            if "--validate" in tool:
                if self.fail_validate:
                    raise failure
                if self.change_live_on_validate:
                    self.live = {"apps": {}}
            return SimpleNamespace(stdout=json.dumps(self.disk(), indent=2).encode())
        self.assertEqual(tool[1:], ["reload", *tool[2:6]])
        if self.fail_reload == "before":
            raise failure
        self.live = self.disk()
        if self.fail_reload == "after":
            self.fail_reload = None
            raise failure
        return SimpleNamespace(stdout=b"")

    def run_site(self, action="check", *, domain=HOST, expected=None, upstream=None):
        args = SimpleNamespace(config=str(self.config), domain=domain, action=action,
                               site=str(self.new), expected=expected, upstream=upstream)
        return sites.run(args, owner=os.getuid())

    def reloads(self):
        return sum(call[:4] == ("exec", "edge", "caddy", "reload") for call in self.calls)

    def install_existing(self):
        self.target.write_bytes(SITE)
        self.target.chmod(0o640)
        self.live = self.disk()

    def test_create_update_remove_and_identical_put(self):
        self.assertEqual(self.run_site(domain=HOST.upper()), "shared")
        self.new.write_bytes(SITE)
        self.assertEqual(self.run_site("put"), "shared")
        self.assertEqual(self.target.read_bytes(), SITE)
        self.assertEqual(stat.S_IMODE(self.target.stat().st_mode), 0o600)
        self.assertEqual(self.reloads(), 1)
        self.assertEqual(self.run_site(expected=self.expected), "shared")
        self.assertEqual(self.run_site("put", expected=self.expected), "shared")
        self.assertEqual(self.reloads(), 1)
        self.new.write_bytes(UPDATE)
        self.assertEqual(self.run_site("put", expected=self.expected), "shared")
        self.assertEqual(self.target.read_bytes(), UPDATE)
        self.expected.write_bytes(UPDATE)
        self.assertEqual(self.run_site("remove", expected=self.expected), "shared")
        self.assertFalse(self.target.exists())
        self.assertEqual(self.reloads(), 3)
        self.assertEqual(self.live, self.disk())

    def test_sole_catch_all_can_transition_to_wrapped_fallback(self):
        self.baseline = [{"handle": [response("fallback")]}]
        self.live = self.disk()
        disk = self.disk

        def wrapped():
            result = disk()
            if self.target.exists():
                routes = result["apps"]["http"]["servers"]["srv0"]["routes"]
                routes[-1] = {"terminal": True, "handle": [{"handler": "subroute",
                                                           "routes": [routes[-1]]}]}
            return result

        # Construct the JSON Caddy would emit in this case; geometry and I/O
        # still use the same real filesystem and Docker stub as the other tests.
        self.disk = wrapped
        self.assertEqual(self.run_site("put"), "shared")
        self.expected.write_bytes(UPDATE)
        self.assertEqual(self.run_site("remove", expected=self.expected), "shared")

    def test_wildcard_and_exact_collisions(self):
        for host in ("*.example", HOST.upper()):
            with self.subTest(host=host):
                self.baseline[0] = route(host, response("occupied"))
                self.live = self.disk()
                with self.assertRaisesRegex(sites.SiteError, "occupied"):
                    self.run_site()
                self.assertFalse(self.target.exists())

    def test_untracked_site_and_exact_byte_mismatch(self):
        self.install_existing()
        with self.assertRaisesRegex(sites.SiteError, "already exists"):
            self.run_site()
        self.expected.write_bytes(SITE + b"\n")
        for action in ("check", "put", "remove"):
            with self.subTest(action=action):
                with self.assertRaisesRegex(sites.SiteError, "expected bytes"):
                    self.run_site(action, expected=self.expected)
        self.assertEqual(self.calls, [])

    def test_initial_live_drift_prevents_any_mutation(self):
        self.live = {"apps": {}}
        with self.assertRaisesRegex(sites.SiteError, "live configuration differs"):
            self.run_site("put")
        self.assertEqual(list(self.sites.iterdir()), [])
        self.assertEqual(self.reloads(), 0)

    def test_unimported_shadowed_and_unrelated_changes_rolled_back(self):
        for attribute, value, message in [
            ("imports_site", False, "not effective"),
            ("shadow", True, "not be effective"),
            ("extra_route", route("unrelated.example", response("new")), "unrelated"),
            ("other_changes", True, "unrelated"),
        ]:
            with self.subTest(attribute=attribute):
                original = getattr(self, attribute)
                setattr(self, attribute, value)
                with self.assertRaisesRegex(sites.SiteError, message):
                    self.run_site("put")
                self.assertEqual(list(self.sites.iterdir()), [])
                setattr(self, attribute, original)
        self.assertEqual(self.reloads(), 0)

    def test_validation_failure_restores_original(self):
        self.install_existing()
        self.fail_validate = True
        with self.assertRaisesRegex(sites.SiteError, "validation failed") as raised:
            self.run_site("remove", expected=self.expected)
        self.assertNotIn(PRIVATE, str(raised.exception))
        self.assertEqual(self.target.read_bytes(), SITE)
        self.assertEqual(stat.S_IMODE(self.target.stat().st_mode), 0o640)
        self.assertEqual(list(self.sites.iterdir()), [self.target])
        self.assertEqual(self.reloads(), 0)
        self.assertEqual(self.live, self.disk())

    def test_reload_failure_before_or_after_activation(self):
        self.install_existing()
        for outcome, reloads in (("before", 1), ("after", 2)):
            with self.subTest(outcome=outcome):
                self.calls.clear()
                self.fail_reload = outcome
                with self.assertRaisesRegex(sites.SiteError, "reload failed"):
                    self.run_site("put", expected=self.expected)
                self.assertEqual(self.target.read_bytes(), SITE)
                self.assertEqual(self.live, self.disk())
                self.assertEqual(self.reloads(), reloads)

    def test_live_drift_during_validation_is_not_reloaded(self):
        self.change_live_on_validate = True
        with self.assertRaisesRegex(sites.SiteError, "live configuration changed"):
            self.run_site("put")
        self.assertFalse(self.target.exists())
        self.assertEqual(self.reloads(), 0)
        self.assertEqual(self.live, {"apps": {}})

    def test_upstream_collision_is_opt_in_and_allows_tunvi_project(self):
        self.endpoints["peer"] = self.container("another", aliases=["TuNvI"])
        self.assertEqual(self.run_site(), "shared")
        self.assertFalse(any(call[0] == "network" for call in self.calls))
        with self.assertRaisesRegex(sites.SiteError, "upstream name is occupied"):
            self.run_site(upstream="tunvi")
        self.endpoints["peer"]["Config"]["Labels"] = {"com.docker.compose.project": "tunvi"}
        self.assertEqual(self.run_site(upstream="tunvi"), "shared")
        self.endpoints["peer"] = self.container("tunvi")
        with self.assertRaisesRegex(sites.SiteError, "upstream name is occupied"):
            self.run_site(upstream="tunvi")

    def test_requires_network_and_directory_bind(self):
        self.attached = False
        with self.assertRaisesRegex(sites.SiteError, "not attached"):
            self.run_site()
        self.attached = True
        for hidden in ("/etc/caddy/sites", "/etc/caddy/sites/" + self.target.name):
            with self.subTest(hidden=hidden):
                self.mounts.append({"Type": "volume", "Destination": hidden})
                with self.assertRaisesRegex(sites.SiteError, "directory bind"):
                    self.run_site()
                self.mounts.pop()

    def test_config_and_site_path_protection(self):
        self.config.chmod(0o660)
        with self.assertRaisesRegex(sites.SiteError, "unsafe ownership"):
            self.run_site()
        self.config.chmod(0o600)
        actual = self.config.with_suffix(".real")
        self.config.rename(actual)
        self.config.symlink_to(actual)
        with self.assertRaisesRegex(sites.SiteError, "cannot read proxy"):
            self.run_site()
        self.config.unlink()
        actual.rename(self.config)
        self.root.chmod(0o770)
        with self.assertRaisesRegex(sites.SiteError, "unsafe ownership"):
            self.run_site()
        self.root.chmod(0o700)
        self.config_data["extra"] = PRIVATE
        self.write_config()
        with self.assertRaisesRegex(sites.SiteError, "schema"):
            self.run_site()
        del self.config_data["extra"]
        self.write_config()
        self.target.symlink_to(self.new)
        with self.assertRaisesRegex(sites.SiteError, "regular files"):
            self.run_site("put")
        self.target.unlink()
        sibling = self.sites / "untrusted.caddy"
        sibling.write_bytes(SITE)
        sibling.chmod(0o666)
        with self.assertRaisesRegex(sites.SiteError, "unsafe ownership"):
            self.run_site()
        real_sites = self.sites.with_name("real-sites")
        self.sites.rename(real_sites)
        self.sites.symlink_to(real_sites)
        with self.assertRaises(OSError):
            self.run_site()
        self.assertEqual(self.calls, [])

    def test_domains_and_parser_redaction(self):
        for domain in ("../escape", "*.example", "foo.example:443", "bücher.example",
                       "bad-.example", "good.example.", "127.0.0.1", "foo/bar.example"):
            with self.subTest(domain=domain):
                with self.assertRaisesRegex(sites.SiteError, "invalid DNS"):
                    self.run_site(domain=domain)
        for args in ([PRIVATE], ["--config", str(self.config), "remove", HOST]):
            with contextlib.redirect_stderr(io.StringIO()) as output:
                with self.assertRaises(SystemExit) as raised:
                    sites.main(args)
                self.assertEqual(raised.exception.code, 2)
            self.assertNotIn(PRIVATE, output.getvalue())
            self.assertNotIn(str(self.config), output.getvalue())
        self.assertEqual(self.calls, [])


if __name__ == "__main__":
    unittest.main()
