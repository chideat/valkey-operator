#!/usr/bin/env python3
"""Generate the tables of internal/builder/configtable.

For each Valkey minor version given:

- names_generated.go, read from src/config.c of that branch of valkey-io/valkey:
  - every name the server's config file accepts: the config names and their
    aliases, hidden ones included, but not the ones compiled only with
    LOG_REQ_RES (test builds); the deprecated names; and the directives the
    loader handles itself (include, loadmodule, rename-command, sentinel,
    user, and role from 9.2);
  - the deprecated names, which the loader accepts and ignores;
  - each alias with the name it stands for.
- defaults_generated.go, read from a fresh server of the valkey/valkey image
  of that version: the value CONFIG GET * returns for each config, kept only
  when CONFIG SET accepts it back. maxclients is left out: the server lowers
  it to what the file descriptor limit allows, so the value of a fresh
  container is no default.

It needs Docker, and fails when CONFIG GET * returns a name the names table
does not have. Run it when a Valkey version is added:

    python3 hack/valkey-config-table.py 7.2 8.0 8.1 9.0 9.1 9.2
"""

import json
import re
import socket
import subprocess
import sys
import time
import urllib.request

DIR = "internal/builder/configtable/"
HEADER = "hack/boilerplate.go.txt"
URL = "https://raw.githubusercontent.com/valkey-io/valkey/{version}/src/config.c"
IMAGE = "valkey/valkey:{version}"
HOST_DEPENDENT = {"maxclients"}


def block(src, start, end):
    begin = src.index(start)
    return src[begin:src.index(end, begin)]


def parse_config_c(src):
    """Returns the accepted names, the deprecated names and the aliases."""
    found, aliases = set(), {}
    cond = None
    for line in block(src, "standardConfig static_configs[]", "\n};").split("\n"):
        stripped = line.strip()
        if stripped.startswith("#if"):
            cond = stripped
            continue
        if stripped.startswith("#endif"):
            cond = None
            continue
        if cond and "LOG_REQ_RES" in cond:
            continue
        for m in re.finditer(r'create\w+Config\("([^"]+)",\s*(?:"([^"]*)"|NULL)', stripped):
            found.add(m.group(1).lower())
            if m.group(2):
                found.add(m.group(2).lower())
                aliases[m.group(2).lower()] = m.group(1).lower()
    deprecated = {n.lower() for n in re.findall(
        r'\{"([a-z0-9_-]+)"', block(src, "deprecatedConfig deprecated_configs[]", "};"))}
    found |= deprecated
    found |= {n.lower() for n in re.findall(
        r'strcasecmp\(argv\[0\],\s*"([a-z0-9_-]+)"\)', block(src, "void loadServerConfigFromString", "\n}\n"))}
    return found, deprecated, aliases


class Conn:
    """A RESP2 client just big enough for CONFIG GET and CONFIG SET."""

    def __init__(self, port):
        self.sock = socket.create_connection(("127.0.0.1", port), timeout=10)
        self.file = self.sock.makefile("rb")

    def do(self, *args):
        out = b"*%d\r\n" % len(args)
        for arg in args:
            data = arg.encode()
            out += b"$%d\r\n%s\r\n" % (len(data), data)
        self.sock.sendall(out)
        return self.read()

    def read(self):
        line = self.file.readline().rstrip(b"\r\n")
        kind, rest = line[:1], line[1:]
        if kind == b"+":
            return rest.decode()
        if kind == b"-":
            return RuntimeError(rest.decode())
        if kind == b":":
            return int(rest)
        if kind == b"$":
            size = int(rest)
            return None if size < 0 else self.file.read(size + 2)[:-2].decode()
        if kind == b"*":
            size = int(rest)
            return None if size < 0 else [self.read() for _ in range(size)]
        raise ValueError(f"unexpected reply {line!r}")


def server_defaults(version, names):
    container = subprocess.run(
        ["docker", "run", "-d", "--rm", "-p", "127.0.0.1::6379", IMAGE.format(version=version)],
        check=True, capture_output=True, text=True).stdout.strip()
    try:
        port = int(subprocess.run(["docker", "port", container, "6379/tcp"], check=True,
                                  capture_output=True, text=True).stdout.split()[0].rsplit(":", 1)[1])
        for _ in range(50):
            try:
                conn = Conn(port)
                if conn.do("PING") == "PONG":
                    break
            except OSError:
                pass
            time.sleep(0.2)
        else:
            sys.exit(f"{version}: the server did not answer")

        reply = conn.do("CONFIG", "GET", "*")
        if not isinstance(reply, list) or not all(isinstance(item, str) for item in reply):
            sys.exit(f"{version}: unexpected reply to CONFIG GET *: {reply!r}")
        items = [str(item) for item in reply]
        values = dict(zip(items[0::2], items[1::2]))
        unknown = sorted(n for n in values if n.lower() not in names)
        if unknown:
            sys.exit(f"{version}: CONFIG GET * returns names src/config.c does not have: {unknown}")
        defaults = {}
        for name, value in values.items():
            if name in HOST_DEPENDENT:
                continue
            if conn.do("CONFIG", "SET", name, value) == "OK":
                defaults[name.lower()] = value
        return defaults
    finally:
        subprocess.run(["docker", "rm", "-f", container], capture_output=True)


def go_file(header, lines):
    return "\n".join([header, "", "// Code generated by hack/valkey-config-table.py; DO NOT EDIT.", "",
                      "package configtable", ""] + lines) + "\n"


def main(versions):
    with open(HEADER) as f:
        header = f.read().rstrip("\n")
    names_out = [
        "// names lists, for each Valkey minor version, every name its config file accepts,",
        "// read from src/config.c of that version.",
        "var names = map[string][]string{",
    ]
    deprecated_out = [
        "",
        "// deprecated lists, for each Valkey minor version, the names its config file accepts",
        "// and ignores.",
        "var deprecated = map[string][]string{",
    ]
    aliases_out = [
        "",
        "// aliases maps, for each Valkey minor version, each alias to the name it stands for.",
        "var aliases = map[string]map[string]string{",
    ]
    defaults_out = [
        "// defaults maps, for each Valkey minor version, each config to its value on a fresh",
        "// server of the valkey/valkey image of that version, as CONFIG GET returns it, for the",
        "// configs whose value CONFIG SET accepts back. maxclients is left out: its value",
        "// depends on the file descriptor limit of the host.",
        "var defaults = map[string]map[string]string{",
    ]
    for version in versions:
        with urllib.request.urlopen(URL.format(version=version), timeout=60) as resp:
            found, deprecated, aliases = parse_config_c(resp.read().decode())
        defaults = server_defaults(version, found)
        names_out += [f'\t"{version}": {{'] + [f'\t\t"{n}",' for n in sorted(found)] + ["\t},"]
        deprecated_out += [f'\t"{version}": {{'] + [f'\t\t"{n}",' for n in sorted(deprecated)] + ["\t},"]
        aliases_out += [f'\t"{version}": {{'] + [f'\t\t"{a}": "{n}",' for a, n in sorted(aliases.items())] + ["\t},"]
        defaults_out += [f'\t"{version}": {{'] + [f'\t\t"{n}": {json.dumps(v)},' for n, v in sorted(defaults.items())] + ["\t},"]
        print(f"{version}: {len(found)} names, {len(deprecated)} deprecated, {len(aliases)} aliases, {len(defaults)} defaults")
    with open(DIR + "names_generated.go", "w") as f:
        f.write(go_file(header, names_out + ["}"] + deprecated_out + ["}"] + aliases_out + ["}"]))
    with open(DIR + "defaults_generated.go", "w") as f:
        f.write(go_file(header, defaults_out + ["}"]))
    subprocess.run(["gofmt", "-w", DIR + "names_generated.go", DIR + "defaults_generated.go"], check=True)


if __name__ == "__main__":
    if len(sys.argv) < 2:
        sys.exit(__doc__)
    main(sys.argv[1:])
