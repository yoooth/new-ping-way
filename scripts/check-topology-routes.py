#!/usr/bin/env python3
"""Read-only verification of Linux routing for all configured checks."""
import argparse
import json
import shutil
import subprocess
import sys

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("config")
    args = parser.parse_args()
    if not shutil.which("ip"):
        parser.error("requires Linux iproute2 (ip command)")
    with open(args.config, encoding="utf-8") as f:
        cfg = json.load(f)
    failed = False
    for check in cfg["checks"]:
        if check["kind"] == "local":
            continue
        source, target = check.get("sourceIP"), check.get("target")
        if not check.get("enabled"):
            print(f"{check['id']:<23} DISABLED (configuration pending)")
            continue
        expected = check.get("expectedGateway") or ""
        if not source or not target:
            print(f"{check['id']:<23} FAIL missing source/target")
            failed = True
            continue
        command = ["ip", "-j", "-4", "route", "get", target, "from", source]
        try:
            result = subprocess.run(command, capture_output=True, text=True, check=True, timeout=5)
            entries = json.loads(result.stdout)
            entry = entries[0]
            actual = entry.get("gateway", "")
            ok = len(entries) == 1 and actual == expected and bool(entry.get("dev")) and entry.get("type", "unicast") in ("unicast", "local")
            print(f"{check['id']:<23} {'OK' if ok else 'FAIL'} {source} -> {target} via {actual or 'on-link'} dev {entry.get('dev','?')} (expected {expected or 'on-link'})")
            failed |= not ok
        except (subprocess.SubprocessError, OSError, ValueError, IndexError, TypeError) as exc:
            print(f"{check['id']:<23} FAIL {exc}")
            failed = True
    return int(failed)

if __name__ == "__main__":
    sys.exit(main())
