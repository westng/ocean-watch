import copy
import json
import os
import queue
import stat
import subprocess
import tempfile
import threading
import unittest
import zipfile
from pathlib import Path
from unittest.mock import patch

from scripts import package_sailry as sailry


class SailryPackageTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="ocean-watch-sailry-")
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        identity = {"name": "ocean-watch", "version": "3.0.0+codex.test", "author": {"name": "test"},
                    "homepage": "https://example.com", "repository": "https://example.com/repo", "license": "MIT"}
        self.write(".codex-plugin/plugin.json", sailry.encode_json(identity))
        resources = {".mcp.json": sailry.encode_json({"mcpServers": {"ocean-watch": {"env": {"CONTRACT": "fixture"}}}}),
                     "bin/ocean-watch-launcher": b"#!/bin/sh\n", "skills/example/run": b"#!/bin/sh\n"}
        self.manifest = {"schema_version": 1, "version": identity["version"],
                         "plugin": {"name": "ocean-watch", "version": identity["version"],
                                    "sha256": sailry.digest(sailry.encode_json(identity))},
                         "resources": {}, "sha256": {}}
        for name, content in resources.items():
            self.write(name, content)
            self.manifest["resources"][name] = sailry.digest(content)
        for target in sailry.TARGETS:
            name = f"ocean-watch_{target}" + (".exe" if target.startswith("windows_") else "")
            self.write(".codex-plugin/bin/" + name, target.encode())
            self.manifest["sha256"][name] = sailry.digest(target.encode())
        self.write("LICENSE", b"MIT\n")
        self.save_manifest()

    def write(self, name, content):
        path = self.root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content)

    def save_manifest(self):
        self.write(".codex-plugin/runtime-manifest.json", sailry.encode_json(self.manifest))

    def test_all_targets_are_self_contained_and_source_manifest_is_unchanged(self):
        before = (self.root / ".codex-plugin/runtime-manifest.json").read_bytes()
        for target in sailry.TARGETS:
            with self.subTest(target=target):
                files = sailry.package_files(self.root, target)
                derived = json.loads(files[".codex-plugin/runtime-manifest.json"])
                server = json.loads(files["mcp.json"])["mcpServers"]["ocean-watch"]
                binaries = [name for name in files if name.startswith(".codex-plugin/bin/")]
                self.assertEqual(len(binaries), 1)
                self.assertEqual(server["command"], "./" + binaries[0])
                self.assertEqual(server["env"], {"CONTRACT": "fixture"})
                self.assertEqual(server["args"], ["mcp", "proxy", "--stdio", "--plugin-root", "${PLUGIN_ROOT}"])
                self.assertEqual(json.loads(files["plugin.json"])["version"], "3.0.0")
                self.assertEqual(set(derived["sha256"]), {Path(binaries[0]).name})
                for name, expected in derived["resources"].items():
                    self.assertEqual(sailry.digest(files[name]), expected)
        self.assertEqual((self.root / ".codex-plugin/runtime-manifest.json").read_bytes(), before)

    def test_corruption_and_missing_resources_stop_packaging(self):
        for name in (".codex-plugin/plugin.json", ".codex-plugin/bin/ocean-watch_darwin_arm64", "skills/example/run"):
            original = (self.root / name).read_bytes()
            with self.subTest(name=name):
                self.write(name, b"changed")
                with self.assertRaises(ValueError):
                    sailry.package_files(self.root, "darwin_arm64")
                (self.root / name).unlink()
                with self.assertRaises(ValueError):
                    sailry.package_files(self.root, "darwin_arm64")
                self.write(name, original)

    def test_unsafe_and_reserved_resource_paths_are_rejected(self):
        original = copy.deepcopy(self.manifest)
        for name in ("../escape", "/absolute", "skills/../escape", "a\\b", "C:/escape", "a\nb", "plugin.json"):
            with self.subTest(name=name):
                self.manifest = copy.deepcopy(original)
                self.manifest["resources"][name] = sailry.digest(b"bad")
                if name == "plugin.json":
                    self.write(name, b"bad")
                self.save_manifest()
                with self.assertRaises(ValueError):
                    sailry.package_files(self.root, "darwin_arm64")

    @unittest.skipIf(os.name == "nt", "symlinks require an elevated Windows account")
    def test_symlink_resource_is_rejected(self):
        path = self.root / "skills/example/run"
        path.unlink()
        path.symlink_to(self.root / "bin/ocean-watch-launcher")
        with self.assertRaisesRegex(ValueError, "symlinks"):
            sailry.package_files(self.root, "darwin_arm64")

    def test_size_and_entry_limits_fail_before_publishing(self):
        for field in ("MAX_BYTES", "MAX_ENTRIES"):
            with self.subTest(field=field), patch.object(sailry, field, 1):
                with self.assertRaisesRegex(ValueError, "host limits"):
                    sailry.build_package(self.root, self.root / "output", "darwin_arm64")
                self.assertFalse((self.root / "output").exists())

    def test_zip_is_reproducible_and_preserves_executable_permissions(self):
        first = sailry.build_package(self.root, self.root / "output", "darwin_arm64")
        second = sailry.build_package(self.root, self.root / "output", "darwin_arm64")
        self.assertEqual(first["sha256"], second["sha256"])
        with zipfile.ZipFile(first["path"]) as archive:
            self.assertTrue(archive.getinfo("skills/example/run").external_attr >> 16 & stat.S_IXUSR)
            self.assertFalse(archive.getinfo("plugin.json").external_attr >> 16 & stat.S_IXUSR)
            self.assertIsNone(archive.testzip())


class SailryMCPPackageTests(unittest.TestCase):
    def test_packaged_mcp_from_unrelated_directory_with_isolated_state(self):
        # Exercise the actual built payload. This is a protocol/package probe,
        # not a claim of installation or UI acceptance by the Sailry desktop.
        with tempfile.TemporaryDirectory(prefix="Ocean Watch Sailry 空格 $ '") as temporary:
            base = Path(temporary).resolve()
            result = sailry.build_package(sailry.ROOT, base, sailry.host_target())
            root = base / "installed plugin"
            with zipfile.ZipFile(result["path"]) as archive:
                archive.extractall(root)
                for item in archive.infolist():
                    (root / item.filename).chmod((item.external_attr >> 16) & 0o777)
            self.assertEqual(sorted(path.parent.name for path in root.glob("skills/*/SKILL.md")),
                             ["ads-plan-monitor", "qc-plan-monitor", "xt-plan-monitor"])
            server = json.loads((root / "mcp.json").read_text())["mcpServers"]["ocean-watch"]
            env = {key: value for key, value in os.environ.items()
                   if key.upper() in {"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR", "LANG"}}
            env.update(server["env"])
            env.update({"OCEAN_WATCH_HOME": str(base / "ocean-state"), "CODEX_HOME": str(base / "codex-state"),
                        "PLUGIN_ROOT": str(root), "PLUGIN_DATA": str(base / "plugin-data")})
            args = [arg.replace("${PLUGIN_ROOT}", str(root)) for arg in server["args"]]
            with tempfile.TemporaryFile(mode="w+") as errors:
                process = subprocess.Popen([str(root / server["command"]), *args], cwd=base, env=env,
                                           stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=errors,
                                           text=True, encoding="utf-8")
                received = queue.Queue()

                def read_output():
                    for line in process.stdout:
                        received.put(json.loads(line))
                    received.put(None)

                reader = threading.Thread(target=read_output, daemon=True)
                reader.start()

                def send(value):
                    process.stdin.write(json.dumps({"jsonrpc": "2.0", **value}) + "\n")
                    process.stdin.flush()

                def request(identifier, method, params):
                    send({"id": identifier, "method": method, "params": params})
                    while True:
                        message = received.get(timeout=45)
                        if message is None:
                            errors.seek(0)
                            self.fail("MCP process exited before responding: " + errors.read())
                        if message.get("id") == identifier:
                            self.assertNotIn("error", message)
                            return message["result"]

                try:
                    request(1, "initialize", {"protocolVersion": "2024-11-05", "capabilities": {},
                                              "clientInfo": {"name": "sailry-package-probe", "version": "1"}})
                    send({"method": "notifications/initialized"})
                    tools = request(2, "tools/list", {})["tools"]
                    self.assertEqual(len(tools), 40)
                    self.assertEqual(len({tool["name"] for tool in tools}), 40)
                    for index, channel in enumerate(("all", "marketing", "qianchuan", "star_map", "shared"), 3):
                        response = request(index, "tools/call", {"name": "get_capabilities", "arguments": {"channel": channel}})
                        self.assertFalse(response.get("isError", False))
                        content = response["structuredContent"]
                        self.assertTrue(content["ok"])
                        self.assertTrue(content["commands"])
                        if channel != "all":
                            self.assertTrue(all(item["channel"] in {channel, "shared"} for item in content["commands"]))
                    process.stdin.close()
                    self.assertEqual(process.wait(timeout=15), 0)
                finally:
                    if process.poll() is None:
                        process.kill()
                        process.wait(timeout=10)
                    if not process.stdin.closed:
                        process.stdin.close()
                    reader.join(timeout=5)
                    process.stdout.close()


if __name__ == "__main__":
    unittest.main()
