#!/usr/bin/env python3
"""Build a portable Sailry package without installing or changing a host profile.

Sailry v0.3.3 limits expanded packages to 128 MiB / 1024 entries. Ship one
verified platform binary and narrow the derived runtime manifest accordingly.
"""

import argparse
import hashlib
import json
import platform
import stat
import tempfile
import zipfile
from pathlib import Path, PurePosixPath

ROOT = Path(__file__).resolve().parents[1]
TARGETS = ("darwin_arm64", "darwin_amd64", "linux_arm64", "linux_amd64", "windows_amd64")
MAX_BYTES = 128 * 1024 * 1024
MAX_ENTRIES = 1024
SCHEMA_ROOT = "https://agent-plugins.org/schemas/1.0.0/"


def host_target():
    system = {"Darwin": "darwin", "Linux": "linux", "Windows": "windows"}.get(platform.system())
    arch = {"arm64": "arm64", "aarch64": "arm64", "x86_64": "amd64", "AMD64": "amd64"}.get(platform.machine())
    target = f"{system}_{arch}"
    if target not in TARGETS:
        raise ValueError("unsupported platform; specify --target explicitly")
    return target


def encode_json(value):
    return (json.dumps(value, ensure_ascii=False, indent=2) + "\n").encode("utf-8")


def digest(content):
    return hashlib.sha256(content).hexdigest()


def read_resource(root, name):
    path = PurePosixPath(name)
    if (not name or name == "." or path.is_absolute() or ".." in path.parts
            or path.as_posix() != name or "\\" in name or ":" in name
            or len(path.parts) > 32 or any(ord(char) < 32 or ord(char) == 127 for char in name)):
        raise ValueError(f"invalid package resource path: {name}")
    source = root
    for part in path.parts:
        source = source / part
        if source.is_symlink():
            raise ValueError(f"package resources must not be symlinks: {name}")
    if not source.is_file():
        raise ValueError(f"package resource is missing or not a file: {name}")
    return source.read_bytes()


def package_files(root, target):
    if target not in TARGETS:
        raise ValueError(f"unsupported Sailry target: {target}")
    root = Path(root).resolve()
    manifest = json.loads(read_resource(root, ".codex-plugin/runtime-manifest.json"))
    identity_bytes = read_resource(root, ".codex-plugin/plugin.json")
    identity = json.loads(identity_bytes)
    version = identity.get("version", "")
    if (manifest.get("schema_version") != 1 or identity.get("name") != "ocean-watch"
            or manifest.get("version") != version or not version
            or manifest.get("plugin") != {"name": "ocean-watch", "version": version, "sha256": digest(identity_bytes)}):
        raise ValueError("runtime manifest identity or plugin hash is invalid")

    binary = f"ocean-watch_{target}" + (".exe" if target.startswith("windows_") else "")
    binary_path = f".codex-plugin/bin/{binary}"
    binary_bytes = read_resource(root, binary_path)
    if digest(binary_bytes) != manifest.get("sha256", {}).get(binary):
        raise ValueError("runtime binary hash mismatch; rebuild before packaging")

    files = {".codex-plugin/plugin.json": identity_bytes, binary_path: binary_bytes}
    resources = manifest.get("resources")
    if not isinstance(resources, dict) or not resources:
        raise ValueError("runtime resource manifest is missing")
    for name, expected in resources.items():
        content = read_resource(root, name)
        if digest(content) != expected:
            raise ValueError(f"runtime resource hash mismatch: {name}")
        if name in files or name in {"plugin.json", "mcp.json", ".codex-plugin/runtime-manifest.json"}:
            raise ValueError(f"reserved Sailry package resource: {name}")
        files[name] = content

    plugin = {"$schema": SCHEMA_ROOT + "plugin.schema.json"}
    for field in ("name", "author", "homepage", "repository", "license"):
        plugin[field] = identity[field]
    plugin.update({
        "version": version.split("+", 1)[0],
        "description": "巨量引擎盯盘助手：营销与千川投放、报表和星图账号授权；三个渠道 Skill 与本地 MCP。",
        "keywords": ["sailry", "ocean-engine", "advertising", "qianchuan", "mcp"],
    })
    files["plugin.json"] = encode_json(plugin)
    files["mcp.json"] = encode_json({
        "$schema": SCHEMA_ROOT + "mcp.schema.json",
        "mcpServers": {"ocean-watch": {
            "type": "stdio",
            "command": "./" + binary_path,
            "args": ["mcp", "proxy", "--stdio", "--plugin-root", "${PLUGIN_ROOT}"],
            "cwd": "${PLUGIN_ROOT}",
            "env": json.loads(files[".mcp.json"])["mcpServers"]["ocean-watch"]["env"],
        }},
    })
    # This derived manifest describes exactly this platform package. Keep every
    # original resource binding and bind the two generated host declarations too.
    manifest["sha256"] = {binary: digest(binary_bytes)}
    manifest["resources"].update({name: digest(files[name]) for name in ("plugin.json", "mcp.json")})
    files[".codex-plugin/runtime-manifest.json"] = encode_json(manifest)
    files["LICENSE"] = read_resource(root, "LICENSE")
    size, entries = package_size(files)
    if size > MAX_BYTES or entries > MAX_ENTRIES:
        raise ValueError(f"Sailry package exceeds host limits: {size} bytes, {entries} entries")
    return files


def package_size(files):
    directories = {str(parent) for name in files for parent in PurePosixPath(name).parents if str(parent) != "."}
    return sum(map(len, files.values())), len(files) + len(directories)


def file_mode(name):
    executable = name.startswith(".codex-plugin/bin/") or name == "bin/ocean-watch-launcher" or name.endswith("/run")
    return stat.S_IFREG | (0o755 if executable else 0o644)


def build_package(root, output, target):
    files = package_files(root, target)
    version = json.loads(files["plugin.json"])["version"]
    output = Path(output).resolve()
    output.mkdir(parents=True, exist_ok=True)
    destination = output / f"ocean-watch-{version}-sailry-{target}.zip"
    # Deterministic ZIP, published only after all resources and limits pass.
    with tempfile.TemporaryDirectory(prefix=".sailry-package-", dir=output) as temporary:
        archive = Path(temporary) / "plugin.zip"
        with zipfile.ZipFile(archive, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=9) as bundle:
            for name, content in sorted(files.items()):
                entry = zipfile.ZipInfo(name, date_time=(2026, 1, 1, 0, 0, 0))
                entry.create_system = 3
                entry.external_attr = file_mode(name) << 16
                entry.compress_type = zipfile.ZIP_DEFLATED
                bundle.writestr(entry, content, compresslevel=9)
        archive.replace(destination)
    size, entries = package_size(files)
    return {"path": str(destination), "target": target, "version": version,
            "expanded_bytes": size, "entries": entries, "sha256": digest(destination.read_bytes())}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", choices=(*TARGETS, "all"), help="defaults to this machine's platform")
    parser.add_argument("--output", type=Path, default=ROOT / "tmp" / "sailry")
    args = parser.parse_args()
    try:
        targets = TARGETS if args.target == "all" else (args.target or host_target(),)
        for target in targets:
            print(json.dumps(build_package(ROOT, args.output, target), ensure_ascii=False))
    except (OSError, ValueError, KeyError) as error:
        parser.exit(1, f"Sailry packaging failed: {error}\n")


if __name__ == "__main__":
    main()
