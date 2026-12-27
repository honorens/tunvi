#!/usr/bin/env python3
"""Manage dedicated Caddyfile sites in a Docker bind-mounted import directory."""

import argparse
import copy
import fcntl
import json
import os
import posixpath
import re
import secrets
import signal
import stat
import subprocess
import sys
from contextlib import contextmanager


class SiteError(Exception):
    """An error whose message is safe to print."""


NAME = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", re.ASCII)
LABEL = re.compile(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", re.ASCII)
DIR = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW
FILE = os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK


def domain_name(value):
    domain = value.lower()
    labels = domain.split(".")
    if (not value.isascii() or len(domain) > 253 or len(labels) < 2
            or labels[-1].isdigit() or not all(map(LABEL.fullmatch, labels))):
        raise SiteError("invalid DNS hostname")
    return domain


def absolute(path):
    return (isinstance(path, str) and path.startswith("/") and not path.startswith("//")
            and path != "/" and posixpath.normpath(path) == path
            and all(ord(char) >= 32 and ord(char) != 127 for char in path))


def protected(info, owner, ancestor=False):
    if info.st_mode & 0o022 or (info.st_uid != owner and not (ancestor and info.st_uid == 0)):
        raise SiteError("unsafe ownership or permissions on proxy configuration or sites")


@contextmanager
def directory(path, owner, ancestor=False):
    """Open without following any symlink, including in intermediate components."""
    fd = os.open("/", DIR)
    try:
        protected(os.fstat(fd), owner, ancestor=True)
        for part in path.split("/")[1:]:
            if part:
                child = os.open(part, DIR, dir_fd=fd)
                os.close(fd)
                fd = child
                protected(os.fstat(fd), owner, ancestor=True)
        protected(os.fstat(fd), owner, ancestor=ancestor)
        yield fd
    finally:
        os.close(fd)


def read_file(path, *, fd=None, owner=None, missing=False):
    try:
        handle = os.open(path, FILE, dir_fd=fd)
    except FileNotFoundError:
        if missing:
            return None, None
        raise
    with os.fdopen(handle, "rb") as file:
        info = os.fstat(file.fileno())
        if not stat.S_ISREG(info.st_mode):
            raise SiteError("site and configuration inputs must be regular files")
        if owner is not None:
            protected(info, owner)
        return file.read(), info


def json_object(data):
    def unique(pairs):
        result = {}
        for key, value in pairs:
            if key in result:
                raise ValueError
            result[key] = value
        return result

    value = json.loads(data, object_pairs_hook=unique)
    if not isinstance(value, dict):
        raise ValueError
    return value


def same_json(left, right):
    # Key order and whitespace in the admin API and adapter output are immaterial.
    # Array order is meaningful (e.g. route and TLS policy precedence).
    return json.dumps(left, sort_keys=True, allow_nan=False) == json.dumps(
        right, sort_keys=True, allow_nan=False)


def read_config(path, owner):
    if not absolute(path):
        raise SiteError("proxy configuration requires a canonical absolute path")
    parent, filename = posixpath.split(path)
    try:
        with directory(parent, owner, ancestor=True) as fd:
            config = json_object(read_file(filename, fd=fd, owner=owner)[0])
    except (OSError, ValueError):
        raise SiteError("cannot read proxy configuration") from None
    if (config.keys() != {"container", "network", "config", "sites"}
            or not all(isinstance(config[k], str) and NAME.fullmatch(config[k])
                       for k in ("container", "network"))
            or not all(absolute(config[k]) for k in ("config", "sites"))):
        raise SiteError("invalid proxy configuration schema")
    return config


def docker(error, *args):
    try:
        return subprocess.run(["docker", *args], stdin=subprocess.DEVNULL,
                              stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                              check=True, timeout=60).stdout
    except (OSError, subprocess.SubprocessError):
        raise SiteError(error) from None


def inspect(kind, name):
    result = json.loads(docker("Docker inspection failed", kind, "inspect", name))
    if not isinstance(result, list) or len(result) != 1 or not isinstance(result[0], dict):
        raise SiteError("unexpected Docker inspection result")
    return result[0]


def within(path, parent):
    return path == parent or path.startswith(parent.rstrip("/") + "/")


class Caddy:
    def __init__(self, config, filename):
        self.name = config["container"]
        self.network = config["network"]
        self.args = ("--adapter", "caddyfile", "--config", config["config"])
        container = inspect("container", self.name)
        attached = container["NetworkSettings"]["Networks"].get(self.network)
        if not attached or not attached.get("NetworkID"):
            raise SiteError("Caddy is not attached to the configured Docker network")
        self.network_id = attached["NetworkID"]

        # A directory bind (possibly of an ancestor) must expose atomic renames
        # to Caddy. A more specific mount may hide the directory or the site.
        mounts = container["Mounts"]
        sites = config["sites"]
        destinations = []
        for mount in mounts:
            source = mount.get("Source", "")
            if mount["Type"] == "bind" and absolute(source) and within(sites, source):
                dest = posixpath.normpath(posixpath.join(mount["Destination"],
                                                       posixpath.relpath(sites, source)))
                target = posixpath.join(dest, filename)
                if not any(other is not mount and
                           (within(other["Destination"], mount["Destination"]) and
                            within(target, other["Destination"]))
                           for other in mounts):
                    destinations.append(dest)
        if not destinations:
            raise SiteError("sites must be visible in Caddy through a directory bind")
        for dest in destinations:
            self.exec("cannot access the sites directory in Caddy", "test", "-d", dest)

    def exec(self, error, *args):
        return docker(error, "exec", self.name, *args)

    def adapt(self, validate=False):
        flags = ("--validate",) if validate else ()
        return json_object(self.exec("Caddy configuration adaptation or validation failed",
                                     "caddy", "adapt", *self.args, *flags))

    def live(self):
        return json_object(self.exec("cannot read Caddy's live configuration",
                                     "wget", "-qO-", "http://127.0.0.1:2019/config/"))

    def reload(self):
        self.exec("Caddy reload failed", "caddy", "reload", *self.args)

    def check_upstream(self, upstream):
        network = inspect("network", self.network)
        if network["Id"] != self.network_id:
            raise SiteError("Docker network changed during inspection")
        for container_id, endpoint in (network.get("Containers") or {}).items():
            peer = inspect("container", container_id)
            peer_config = peer["Config"]
            attached = peer["NetworkSettings"]["Networks"].get(self.network)
            if not attached or attached.get("NetworkID") != self.network_id:
                raise SiteError("Docker network changed during inspection")
            labels = peer_config.get("Labels") or {}
            names = [endpoint["Name"], peer["Name"].lstrip("/"),
                     labels.get("com.docker.compose.service", "")]
            names += (attached.get("Aliases") or []) + (attached.get("DNSNames") or [])
            if (upstream.lower() in map(str.lower, names)
                    and labels.get("com.docker.compose.project") != "tunvi"):
                raise SiteError("the upstream name is occupied on the Docker network")


def host_matches(pattern, domain):
    # Caddy wildcards match exactly one label. A runtime placeholder cannot
    # reliably be checked for collisions, so treat it as potentially matching.
    pattern = pattern.lower()
    labels = pattern.split(".")
    parts = domain.split(".")
    return ("{" in pattern or
            (len(labels) == len(parts) and all(a in ("*", b) for a, b in zip(labels, parts))))


def host_route(route, domain):
    matchers = route.get("match", [])
    return (route.get("terminal") is True and len(matchers) == 1
            and set(matchers[0]) == {"host"}
            and [host.lower() for host in matchers[0]["host"]] == [domain])


def may_match(route, domain):
    return any("host" not in matcher or any(host_matches(host, domain) for host in matcher["host"])
               for matcher in route.get("match") or [{}])


def occupied(route, domain, named, visited=frozenset()):
    if not may_match(route, domain):
        return False
    for matcher in route.get("match", []):
        if (any(host_matches(host, domain) for host in matcher.get("host", []))
                or "expression" in matcher or any(k.lower() == "host"
                                                   for k in matcher.get("header", {}))):
            return True
    for handler in route.get("handle", []):
        if handler["handler"] == "subroute":
            if any(occupied(child, domain, named, visited)
                   for child in handler.get("routes", [])):
                return True
        if handler["handler"] == "invoke":
            name = handler["name"]
            if name not in visited and occupied(named[name], domain, named, visited | {name}):
                return True
    return False


def strip_host(values, key, domain):
    if key in values:
        values[key] = [value for value in values[key] if value.lower() != domain]
        if not values[key]:
            del values[key]


def strip_policies(values, key, domain, matcher=None):
    if key not in values:
        return
    remaining = []
    for policy in values[key]:
        parent = policy if matcher is None else policy.get("match", {})
        if matcher is None or set(parent) == {matcher}:
            names = matcher or "subjects"
            if any(name.lower() == domain for name in parent.get(names, [])):
                strip_host(parent, names, domain)
                if names not in parent:
                    continue
        remaining.append(policy)
    if remaining:
        values[key] = remaining
    else:
        del values[key]


def normalize_groups(routes, groups):
    # Caddyfile adaptation numbers mutually exclusive route groups globally.
    # A new site may renumber groups in other sites without changing behavior.
    for route in routes:
        if "group" in route:
            route["group"] = groups.setdefault(route["group"], len(groups))
        for handler in route.get("handle", []):
            if handler["handler"] == "subroute":
                normalize_groups(handler.get("routes", []), groups)


def without_site(config, domain, expected):
    """Check for collisions and compare only the changes attributable to a site."""
    other = copy.deepcopy(config)
    apps = other.get("apps", {})
    servers = apps.get("http", {}).get("servers", {})
    found = False
    for server in servers.values():
        routes = []
        dedicated = False
        named = server.get("named_routes", {})
        for route in server.get("routes", []):
            if expected and host_route(route, domain):
                if (dedicated or not route.get("handle") or "group" in route
                        or any(may_match(earlier, domain) for earlier in routes)):
                    raise SiteError("the dedicated site would not be effective")
                dedicated = found = True
            else:
                if occupied(route, domain, named):
                    raise SiteError("the hostname is already occupied in Caddy")
                routes.append(route)
        # Caddy may flatten an unqualified catch-all when it's the lone site.
        if len(routes) == 1 and set(routes[0]) == {"terminal", "handle"}:
            handlers = routes[0]["handle"]
            if (routes[0]["terminal"] is True and len(handlers) == 1
                    and handlers[0].get("handler") == "subroute"
                    and set(handlers[0]) == {"handler", "routes"}):
                routes = handlers[0]["routes"]
        normalize_groups(routes, {})
        if routes:
            server["routes"] = routes
        else:
            server.pop("routes", None)
        if dedicated:
            strip_policies(server, "tls_connection_policies", domain, "sni")
            if "logs" in server:
                strip_host(server["logs"], "skip_hosts", domain)
    if found != expected:
        raise SiteError("the expected dedicated site is not effective in Caddy")
    if expected:
        tls = apps.get("tls", {})
        if "automation" in tls:
            strip_policies(tls["automation"], "policies", domain)
            if not tls["automation"]:
                del tls["automation"]
        if "tls" in apps and not tls:
            del apps["tls"]
    return other


def replace_file(fd, filename, data, info):
    if data is None:
        os.unlink(filename, dir_fd=fd)
    else:
        # A hidden, non-Caddyfile name so no intermediate content is imported.
        temp = ".tunvi-" + secrets.token_hex(16)
        handle = os.open(temp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600, dir_fd=fd)
        try:
            with os.fdopen(handle, "wb") as file:
                if info is not None:
                    os.fchown(file.fileno(), -1, info.st_gid)
                    os.fchmod(file.fileno(), stat.S_IMODE(info.st_mode))
                file.write(data)
                file.flush()
                os.fsync(file.fileno())
            os.replace(temp, filename, src_dir_fd=fd, dst_dir_fd=fd)
        finally:
            try:
                os.unlink(temp, dir_fd=fd)
            except FileNotFoundError:
                pass
    os.fsync(fd)


def update(caddy, fd, filename, domain, old, info, new, before, other, owner):
    attempted = False
    try:
        replace_file(fd, filename, new, info)
        after = caddy.adapt()
        if not same_json(other, without_site(after, domain, new is not None)):
            raise SiteError("the site would change unrelated Caddy configuration")
        if not same_json(after, caddy.adapt(validate=True)):
            raise SiteError("Caddyfile changed during validation")
        if not same_json(before, caddy.live()):
            raise SiteError("Caddy's live configuration changed during the update")
        if not same_json(before, after):
            attempted = True
            caddy.reload()
            if not same_json(after, caddy.live()):
                raise SiteError("Caddy did not load the validated configuration")
    except BaseException:
        try:
            current, _ = read_file(filename, fd=fd, owner=owner, missing=True)
            if current != old:
                if current != new:
                    raise SiteError("the site file changed during the update")
                replace_file(fd, filename, old, info)
            if attempted:
                try:
                    live = caddy.live()
                except (SiteError, ValueError):
                    live = None
                if live is None or not same_json(before, live):
                    # Do not reload if either side shows an unrelated change.
                    if ((live is not None and not same_json(after, live))
                            or not same_json(before, caddy.adapt(validate=True))):
                        raise SiteError("Caddy changed independently during the update")
                    caddy.reload()
                    if not same_json(before, caddy.live()):
                        raise SiteError("Caddy did not restore the previous configuration")
        except (Exception, KeyboardInterrupt):
            raise SiteError("site update failed and rollback could not be verified") from None
        raise


def run(args, owner=0):
    domain = domain_name(args.domain)
    config = read_config(args.config, owner)
    with directory(config["sites"], owner) as fd:
        filename = domain + ".caddy"
        if len(filename) > os.fpathconf(fd, "PC_NAME_MAX"):
            raise SiteError("hostname is too long for a site filename")
        fcntl.flock(fd, fcntl.LOCK_EX)
        # Do not adapt through symlinks, special files or untrusted inputs in
        # the shared import directory. Caddy's *.caddy glob skips hidden files.
        for name in os.listdir(fd):
            if name.endswith(".caddy") and not name.startswith("."):
                file_info = os.stat(name, dir_fd=fd, follow_symlinks=False)
                if not stat.S_ISREG(file_info.st_mode):
                    raise SiteError("imported sites must be regular files")
                protected(file_info, owner)
        old, info = read_file(filename, fd=fd, owner=owner, missing=True)
        if args.expected is not None:
            if old != read_file(args.expected)[0]:
                raise SiteError("site file does not match the expected bytes")
        elif old is not None:
            raise SiteError("site file already exists; expected bytes are required")

        caddy = Caddy(config, filename)
        before = caddy.adapt()
        if not same_json(before, caddy.live()):
            raise SiteError("Caddy's live configuration differs from its Caddyfile")
        other = without_site(before, domain, old is not None)
        if args.action == "check":
            if args.upstream is not None:
                if not NAME.fullmatch(args.upstream):
                    raise SiteError("invalid upstream name")
                caddy.check_upstream(args.upstream)
        else:
            new = read_file(args.site)[0] if args.action == "put" else None
            if old != new:
                update(caddy, fd, filename, domain, old, info, new, before, other, owner)
        return config["network"]


class Parser(argparse.ArgumentParser):
    def error(self, message):
        # argparse's default diagnostics echo untrusted arguments and paths.
        self.exit(2, "sites.py: invalid arguments (see --help)\n")


def interrupted(signum, frame):
    raise SiteError("interrupted")


def main(argv=None):
    parser = Parser(prog="sites.py", description=__doc__, allow_abbrev=False)
    parser.add_argument("--config", required=True, help="absolute proxy configuration path")
    actions = parser.add_subparsers(dest="action", required=True)
    for action in ("check", "put", "remove"):
        command = actions.add_parser(action, allow_abbrev=False)
        command.add_argument("domain")
        if action == "put":
            command.add_argument("site", help="file containing the new site")
        command.add_argument("--expected", required=action == "remove",
                             help="file containing the exact previous site bytes")
        if action == "check":
            command.add_argument("--upstream", help="check for a Docker name or alias collision")
    args = parser.parse_args(argv)
    try:
        print(run(args))
        return 0
    except SiteError as error:
        print(f"sites.py: {error}", file=sys.stderr)
    except KeyboardInterrupt:
        print("sites.py: interrupted", file=sys.stderr)
    except Exception:
        print("sites.py: site operation failed", file=sys.stderr)
    return 1


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, interrupted)
    signal.signal(signal.SIGHUP, interrupted)
    sys.exit(main())
