#!/usr/bin/env python3
"""One quality entry point for developers, Git hooks, and CI. Checks never edit files."""
import argparse
import json
import os
import pathlib
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
TOOLS = pathlib.Path(os.environ.get("MONITOR_QUALITY_TOOLS", ROOT / ".cache/tools"))
VERSIONS = json.loads((ROOT / "scripts/tool-versions.json").read_text())


def run(args, **kwargs):
    print("+ " + " ".join(map(str, args)), flush=True)
    subprocess.run(args, cwd=ROOT, check=True, **kwargs)


def tool(name):
    binary = TOOLS / name
    package, version = VERSIONS[name].rsplit("@", 1)
    module = package.split("/cmd/")[0]
    if not binary.is_file():
        raise RuntimeError(f"{name} missing: run make tools (fixed versions, explicit install)")
    metadata = subprocess.check_output(["go", "version", "-m", str(binary)], text=True)
    if not any(line.split()[:3] == ["mod", module, version] for line in metadata.splitlines()):
        raise RuntimeError(f"{name} version mismatch: run make tools")
    return str(binary)


def install():
    TOOLS.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ, GOBIN=str(TOOLS.resolve()))
    for package in VERSIONS.values():
        run(["go", "install", package], env=env)


def formatting(write=False):
    for command in (
        [tool("goimports"), "-local", "github.com/EthanShen10086/bilibili-dynamic-monitor-trpc-go", "-w" if write else "-l", "cmd", "internal"],
        [tool("gofumpt"), "-w" if write else "-l", "cmd", "internal"],
    ):
        if write:
            run(command)
        else:
            result = subprocess.check_output(command, cwd=ROOT, text=True)
            if result.strip():
                raise RuntimeError("format/import differences; run make fmt:\n" + result)


def lint():
    run([tool("golangci-lint"), "config", "verify"])
    run([tool("golangci-lint"), "run"])


def smoke():
    run(["go", "test", "-race", "-v", "-count=1", "-timeout=2m", "-run", "^TestSmoke_", "./..."])


def unit():
    run(["go", "test", "-race", "-timeout=2m", "./..."])


def coverage():
    profile = ROOT / ".cache/coverage.out"
    profile.parent.mkdir(parents=True, exist_ok=True)
    pkgs = ["./internal/monitor", "./internal/observability", "./internal/trpchost"]
    run(["go", "test", "-coverprofile=" + str(profile), *pkgs])
    out = subprocess.check_output(["go", "tool", "cover", "-func=" + str(profile)], cwd=ROOT, text=True)
    total_line = [ln for ln in out.splitlines() if ln.startswith("total:")]
    if not total_line:
        raise RuntimeError("coverage: failed to parse go tool cover output")
    pct = float(total_line[-1].split()[-1].rstrip("%"))
    floor = float(os.environ.get("COVERAGE_FLOOR", "82.0"))
    print(f"coverage: business packages = {pct:.1f}% (floor {floor:.1f}%)", flush=True)
    if pct < floor:
        raise RuntimeError(f"coverage {pct:.1f}% is below floor {floor:.1f}%")


def verify():
    formatting()
    lint()
    smoke()
    unit()
    coverage()
    run(["go", "mod", "tidy", "-diff"])
    run([tool("govulncheck"), "./..."])
    secrets()


def secrets(history=False):
    run(["python3", "scripts/secret-scan.py", tool("gitleaks"), *(["--history"] if history else [])])


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["tools", "fmt", "fmt-check", "lint", "smoke", "test", "coverage", "verify", "secrets", "secrets-history"])
    action = parser.parse_args().action
    actions = {
        "tools": install,
        "fmt": lambda: formatting(True),
        "fmt-check": formatting,
        "lint": lint,
        "smoke": smoke,
        "test": unit,
        "coverage": coverage,
        "verify": verify,
        "secrets": secrets,
        "secrets-history": lambda: secrets(True),
    }
    try:
        actions[action]()
    except (RuntimeError, subprocess.CalledProcessError) as error:
        print(f"quality: {error}", file=sys.stderr)
        sys.exit(1)
