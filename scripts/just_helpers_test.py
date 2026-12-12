# Copyright The Pit Project Owners. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.
#
# Please see https://officer.openpit.dev and the OWNERS file for details.

"""Recipe helper tests with real files and no Git writes."""

from __future__ import annotations

import contextlib
import copy
import errno
import io
import json
import os
import queue
import re
import shlex
import shutil
import subprocess
import sys
import tempfile
import threading
import types
import unittest
from collections.abc import Iterator
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest.mock import Mock, patch

import just_helpers as helpers


class ReleaseTests(unittest.TestCase):
    def setUp(self) -> None:
        self.original = json.loads(
            (helpers.ROOT / "server.json").read_text(encoding="utf-8")
        )
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name) / "checkout"
        self.root.mkdir()
        root_patch = patch.object(helpers, "ROOT", self.root)
        root_patch.start()
        self.addCleanup(root_patch.stop)
        self.server_path = self.root / "server.json"
        self.write_server(self.original)

    def write_server(self, server: dict) -> None:
        self.server_path.write_text(json.dumps(server) + "\n", encoding="utf-8")

    def command(self, *arguments: str) -> None:
        args = helpers.build_parser().parse_args(arguments)
        args.func(args)

    def test_release_bumps_metadata_in_the_notes_commit(self) -> None:
        notes = self.root.parent / "notes.md"
        notes.write_text(
            "<!-- release-version: 0.3.1 -->\nRelease tooling fixes.\n",
            encoding="utf-8",
        )
        for packages in (
            None,
            [],
            [
                {"identifier": "first", "version": "0.1.0"},
                {"identifier": "second", "version": "0.2.0"},
            ],
        ):
            with self.subTest(packages=packages):
                server = copy.deepcopy(self.original)
                if packages is not None:
                    server["packages"] = packages
                self.write_server(server)

                def git_run(command: list[str], **_: object):
                    stdout = ""
                    if command[1] == "tag" and "--list" in command:
                        stdout = "v0.2.1\nv0.3.0\n"
                    elif command[1] == "branch":
                        stdout = "release\n"
                    elif command[1] == "commit":
                        helpers.check_release_version("0.3.1")
                        self.assertEqual(
                            (self.root / helpers.RELEASE_NOTES).read_bytes(),
                            notes.read_bytes(),
                        )
                    return subprocess.CompletedProcess(command, 0, stdout, "")

                with (
                    patch.object(helpers, "run", side_effect=git_run) as run,
                    patch.object(
                        helpers,
                        "git_succeeds",
                        side_effect=lambda *args: args[0] != "rev-parse",
                    ),
                    patch("sys.stdout", new_callable=io.StringIO),
                ):
                    self.command("release", "patch", str(notes))

                expected = copy.deepcopy(server)
                expected["version"] = "0.3.1"
                if "packages" in expected:
                    for package in expected["packages"]:
                        package["version"] = "0.3.1"
                self.assertEqual(json.loads(self.server_path.read_text()), expected)
                commands = [call.args[0] for call in run.call_args_list]
                self.assertIn(
                    ["git", "add", "--", helpers.RELEASE_NOTES, "server.json"],
                    commands,
                )
                self.assertEqual(
                    [command for command in commands if command[1] == "commit"],
                    [["git", "commit", "--message", "Release 0.3.1"]],
                )
                self.assertEqual(
                    commands[-1],
                    [
                        "git",
                        "tag",
                        "--annotate",
                        "v0.3.1",
                        "refs/heads/release",
                        "--message",
                        "Release 0.3.1",
                    ],
                )

    def test_release_rejects_other_branches_before_writing(self) -> None:
        notes = self.root.parent / "notes.md"
        notes.write_text(
            "<!-- release-version: 0.3.1 -->\nRelease tooling fixes.\n",
            encoding="utf-8",
        )
        original_server = self.server_path.read_bytes()
        for branch, shown in (("main\n", "main"), ("", "a detached HEAD")):
            with self.subTest(branch=branch):

                def git_run(command: list[str], branch: str = branch, **_: object):
                    stdout = ""
                    if command[1] == "tag" and "--list" in command:
                        stdout = "v0.2.1\nv0.3.0\n"
                    elif command[1] == "branch":
                        stdout = branch
                    return subprocess.CompletedProcess(command, 0, stdout, "")

                with (
                    patch.object(helpers, "run", side_effect=git_run) as run,
                    patch.object(
                        helpers,
                        "git_succeeds",
                        side_effect=lambda *args: args[0] != "rev-parse",
                    ),
                    patch("sys.stdout", new_callable=io.StringIO),
                    self.assertRaisesRegex(
                        SystemExit,
                        f"a release is cut on release, not on {re.escape(shown)}$",
                    ),
                ):
                    self.command("release", "patch", str(notes))

                self.assertEqual(self.server_path.read_bytes(), original_server)
                commands = [call.args[0] for call in run.call_args_list]
                self.assertEqual(commands, [["git", "branch", "--show-current"]])

    def test_version_check_accepts_the_repository_manifest(self) -> None:
        self.command("check-release-version", self.original["version"])

    def test_version_check_rejects_server_drift(self) -> None:
        server = copy.deepcopy(self.original)
        server["version"] = "0.1.0"
        self.write_server(server)
        with self.assertRaisesRegex(SystemExit, "server.json version.*0.3.0"):
            self.command("check-release-version", "0.3.0")

    def test_version_check_rejects_each_package_drift(self) -> None:
        for index in range(2):
            with self.subTest(index=index):
                server = copy.deepcopy(self.original)
                server["version"] = "0.3.0-rc.1"
                server["packages"] = [{"version": "0.3.0-rc.1"} for _ in range(2)]
                server["packages"][index]["version"] = "0.2.1"
                self.write_server(server)
                with self.assertRaisesRegex(SystemExit, rf"packages\[{index}\]"):
                    self.command("check-release-version", "0.3.0-rc.1")

    def test_publication_gate_rejects_drift_with_valid_notes(self) -> None:
        notes = self.root / helpers.RELEASE_NOTES
        notes.write_text(
            "<!-- release-version: 0.3.0 -->\nRelease tooling fixes.\n",
            encoding="utf-8",
        )
        server = copy.deepcopy(self.original)
        server["version"] = "0.2.1"
        self.write_server(server)
        with patch.object(helpers, "git_succeeds", return_value=True):
            with self.assertRaisesRegex(SystemExit, "server.json version.*0.3.0"):
                self.command("check-release-notes", "0.3.0")
            server["version"] = "0.3.0"
            self.write_server(server)
            self.command("check-release-notes", "0.3.0")


class SemgrepScanTests(unittest.TestCase):
    VALID_RULE = """rules:
  - id: valid-rule
    pattern: fmt.Println(...)
    message: no printing
    languages: [go]
    severity: ERROR
"""
    BROKEN_RULE = """rules:
  - id: broken-rule
    pattern: "func $X( {"
    message: this pattern does not parse
    languages: [go]
    severity: ERROR
"""

    def setUp(self) -> None:
        bin_dir = (
            helpers.ROOT / ".venv" / ("Scripts" if helpers.is_windows() else "bin")
        )
        self.semgrep = bin_dir / ("semgrep.exe" if helpers.is_windows() else "semgrep")
        if not self.semgrep.is_file():
            self.fail(
                f"semgrep is not installed at {self.semgrep}; "
                "run just install-python-tools"
            )
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.rules = Path(temporary.name) / "rules"
        self.rules.mkdir()
        (self.rules / "valid.yaml").write_text(self.VALID_RULE, encoding="utf-8")
        self.target = Path(temporary.name) / "target.go"
        self.target.write_text("package target\n", encoding="utf-8")

    def scan(self) -> subprocess.CompletedProcess[str]:
        return subprocess.run(
            [
                sys.executable,
                str(helpers.ROOT / "scripts" / "just_helpers.py"),
                "semgrep-scan",
                str(self.semgrep),
                "--config",
                f"{self.rules}/",
                "--error",
                "--timeout",
                "0",
                "--metrics=off",
                "--disable-version-check",
                str(self.target),
            ],
            cwd=helpers.ROOT,
            text=True,
            capture_output=True,
            timeout=300,
        )

    def test_valid_rules_pass(self) -> None:
        result = self.scan()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_incomplete_scan_fails_even_on_zero_exit(self) -> None:
        for error in ("Timeout", ["PartialParsing", []]):
            with self.subTest(error=error):

                def report(
                    args: list[str], error: object = error, **kwargs: object
                ) -> None:
                    path = Path(args[-1].removeprefix("--json-output="))
                    path.write_text(
                        json.dumps({"errors": [{"type": error, "path": "target.go"}]}),
                        encoding="utf-8",
                    )

                args = helpers.build_parser().parse_args(["semgrep-scan", "semgrep"])
                with (
                    patch.object(helpers, "run", report),
                    self.assertRaises(SystemExit),
                ):
                    args.func(args)

    def test_hanging_scan_or_self_test_fails(self) -> None:
        for phase in ("scan", "test"):
            with self.subTest(phase=phase):
                args = helpers.build_parser().parse_args(
                    [
                        f"semgrep-{phase}",
                        sys.executable,
                        "-c",
                        "import time; time.sleep(20)",
                    ]
                )
                with (
                    patch.object(helpers, f"SEMGREP_{phase.upper()}_SECONDS", 0.1),
                    self.assertRaisesRegex(SystemExit, "timed out"),
                ):
                    args.func(args)

    def test_internal_financial_paths(self) -> None:
        work = self.target.parent
        for name in ("ib", "etoro", "newvenue", "marketdata"):
            path = work / "internal" / name
            path.mkdir(parents=True)
            (path / "client.go").write_text(
                f"package {name}\ntype order struct{{ Price float64 }}\n",
                encoding="utf-8",
            )
        report = work / "scan.json"
        result = subprocess.run(
            [
                str(self.semgrep),
                "--config",
                str(helpers.ROOT / "checks/semgrep/financial-types-go.yml"),
                "--error",
                "--disable-version-check",
                "--metrics=off",
                f"--json-output={report}",
                ".",
            ],
            cwd=work,
            timeout=60,
            capture_output=True,
        )
        self.assertEqual(result.returncode, 1, result.stderr)
        data = json.loads(report.read_text(encoding="utf-8"))
        self.assertEqual(data["errors"], [])
        self.assertEqual(
            {Path(item["path"]).parent.name for item in data["results"]},
            {"ib", "etoro", "newvenue"},
        )

    def test_sibling_private_key_declaration(self) -> None:
        self.target.write_text(
            'package target\nimport "fmt"\n'
            "func (c *client) show() { fmt.Print(c.signer) }\n",
            encoding="utf-8",
        )
        sibling = self.target.with_name("client.go")
        sibling.write_text(
            'package target\nimport "crypto/ecdsa"\n'
            "type client struct { signer *ecdsa.PrivateKey }\n",
            encoding="utf-8",
        )
        with self.assertRaises(subprocess.CalledProcessError) as failure:
            helpers.scan_packages(self.semgrep, self.target.parent)
        self.assertEqual(failure.exception.returncode, 1)
        sibling.write_text(
            'package target\nimport "crypto/ecdsa"\n'
            "type client struct { signer *ecdsa.PublicKey }\n",
            encoding="utf-8",
        )
        helpers.scan_packages(self.semgrep, self.target.parent)

    def test_a_rule_that_does_not_parse_fails_the_scan_and_is_named(self) -> None:
        (self.rules / "broken.yaml").write_text(self.BROKEN_RULE, encoding="utf-8")
        result = self.scan()
        self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("broken-rule", result.stdout + result.stderr)


class ResetServeTests(unittest.TestCase):
    def setUp(self) -> None:
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.commit = "a" * 40
        self.release = self.root / "custom.db"
        self.database = Path(f"{self.release}.non-release-{self.commit}")
        self.config = self.root / "setup.json"
        self.config.write_text("{}", encoding="utf-8")
        self.release.write_bytes(b"release data")
        (self.root / helpers.officer_binary()).touch()
        for mock in (
            patch.object(helpers, "ROOT", self.root),
            patch.dict(
                os.environ, {"PIT_OFFICER_SQLITE_PATH": str(self.release)}, clear=True
            ),
        ):
            mock.start()
            self.addCleanup(mock.stop)
        self.timestamp = datetime(
            2026, 11, 13, 14, 15, 16, 123456, tzinfo=timezone(timedelta(hours=2))
        )
        self.backup = Path(f"{self.database}.backup-20261113T141516.123456+0200")

    def command(self, *arguments: str) -> None:
        args = helpers.build_parser().parse_args(arguments)
        args.func(args)

    def test_reset_moves_database_and_sidecars_before_launching_init(self) -> None:
        for dev in (False, True):
            with self.subTest(dev=dev):
                suffixes = ("", "-wal", "-shm", "-journal")
                for suffix in suffixes:
                    Path(f"{self.database}{suffix}").write_bytes(
                        f"contents{suffix}".encode()
                    )

                def run(
                    command: list[str],
                    *,
                    dev: bool = dev,
                    suffixes: tuple[str, ...] = suffixes,
                    **kwargs: object,
                ):
                    if command == ["git", "rev-parse", "HEAD"]:
                        return subprocess.CompletedProcess(
                            command, 0, self.commit + "\n", ""
                        )
                    self.assertEqual(command[1:], ["serve", "-init", str(self.config)])
                    for suffix in suffixes:
                        self.assertFalse(Path(f"{self.database}{suffix}").exists())
                        backup = Path(f"{self.backup}{suffix}")
                        self.assertEqual(
                            backup.read_bytes(), f"contents{suffix}".encode()
                        )
                    if dev:
                        self.assertEqual(
                            kwargs["env"]["OPENPIT_RUNTIME_LIBRARY_PATH"],
                            str(self.root / "runtime"),
                        )
                    return subprocess.CompletedProcess(command, 0)

                with (
                    patch.object(helpers, "datetime") as clock,
                    patch.object(helpers, "run", side_effect=run) as launch,
                    patch.object(
                        helpers,
                        "local_runtime_library",
                        return_value=self.root / "runtime",
                    ),
                ):
                    clock.now.return_value.astimezone.return_value = self.timestamp
                    arguments = (
                        [
                            "run-officer-dev",
                            "--reset-init",
                            str(self.config),
                            "debug",
                            "../pit",
                            "serve",
                        ]
                        if dev
                        else ["run-officer", "--reset-init", str(self.config), "serve"]
                    )
                    self.command(*arguments)
                    self.assertEqual(launch.call_count, 2)
                self.assertEqual(self.release.read_bytes(), b"release data")
                for suffix in suffixes:
                    Path(f"{self.backup}{suffix}").unlink()

    def test_missing_database_still_starts_init(self) -> None:
        with patch.object(helpers, "run") as run:
            run.return_value.stdout = self.commit
            self.command("run-officer", "--reset-init", str(self.config), "serve")
            self.assertEqual(
                run.call_args.args[0][1:], ["serve", "-init", str(self.config)]
            )
        self.assertEqual(list(self.root.glob("*.backup-*")), [])

    def test_backup_collision_preserves_both_files_and_does_not_launch(self) -> None:
        self.database.write_bytes(b"current database")
        self.backup.write_bytes(b"previous backup")
        with (
            patch.object(helpers, "datetime") as clock,
            patch.object(helpers, "run") as run,
        ):
            clock.now.return_value.astimezone.return_value = self.timestamp
            run.return_value.stdout = self.commit
            with self.assertRaisesRegex(
                SystemExit, "backup destination already exists"
            ):
                self.command("run-officer", "--reset-init", str(self.config), "serve")
            self.assertEqual(run.call_count, 1)
        self.assertEqual(self.database.read_bytes(), b"current database")
        self.assertEqual(self.backup.read_bytes(), b"previous backup")

    def test_runtime_state_refuses_reset_before_moving_anything(self) -> None:
        self.database.write_bytes(b"current database")
        (self.root / "officer-runtime.non-release.json").write_text(
            "{}", encoding="utf-8"
        )
        with patch.object(helpers, "run") as run:
            with self.assertRaisesRegex(SystemExit, "stop Officer"):
                self.command("run-officer", "--reset-init", str(self.config), "serve")
            run.assert_not_called()
        self.assertEqual(self.database.read_bytes(), b"current database")

    def test_release_runtime_state_next_to_the_default_path_does_not_block_reset(
        self,
    ) -> None:
        # The per-commit file is opened only by a non-release build, so the
        # state file of a running release build does not guard it.
        self.database.write_bytes(b"per-commit data")
        (self.root / "officer-runtime.json").write_text("{}", encoding="utf-8")

        def run(command: list[str], **_: object):
            if command == ["git", "rev-parse", "HEAD"]:
                return subprocess.CompletedProcess(command, 0, self.commit + "\n", "")
            self.assertEqual(command[1:], ["serve", "-init", str(self.config)])
            self.assertFalse(self.database.exists())
            self.assertEqual(self.backup.read_bytes(), b"per-commit data")
            return subprocess.CompletedProcess(command, 0)

        with (
            patch.object(helpers, "datetime") as clock,
            patch.object(helpers, "run", side_effect=run) as launch,
        ):
            clock.now.return_value.astimezone.return_value = self.timestamp
            self.command("run-officer", "--reset-init", str(self.config), "serve")
            self.assertEqual(launch.call_count, 2)
        self.assertEqual(self.release.read_bytes(), b"release data")

    def test_missing_config_refuses_reset_before_moving_anything(self) -> None:
        self.database.write_bytes(b"current database")
        self.config.unlink()
        with patch.object(helpers, "run") as run:
            with self.assertRaisesRegex(SystemExit, "initialization file not found"):
                self.command("run-officer", "--reset-init", str(self.config), "serve")
            run.assert_not_called()
        self.assertEqual(self.database.read_bytes(), b"current database")

    def test_explicit_database_path_resets_that_file_and_serves_it(self) -> None:
        chosen = self.root / "chosen.db"
        suffixes = ("", "-wal", "-shm", "-journal")
        backup = Path(f"{chosen}.backup-20261113T141516.123456+0200")
        for dev in (False, True):
            with self.subTest(dev=dev):
                self.database.write_bytes(b"per-commit data")
                for suffix in suffixes:
                    Path(f"{chosen}{suffix}").write_bytes(f"chosen{suffix}".encode())

                def run(
                    command: list[str],
                    *,
                    suffixes: tuple[str, ...] = suffixes,
                    **_: object,
                ):
                    self.assertEqual(
                        command,
                        [
                            str(self.root / helpers.officer_binary()),
                            "serve",
                            "-sqlite-path",
                            "chosen.db",
                            "-init",
                            str(self.config),
                        ],
                    )
                    for suffix in suffixes:
                        self.assertFalse(Path(f"{chosen}{suffix}").exists())
                        self.assertEqual(
                            Path(f"{backup}{suffix}").read_bytes(),
                            f"chosen{suffix}".encode(),
                        )
                    return subprocess.CompletedProcess(command, 0)

                with (
                    patch.object(helpers, "datetime") as clock,
                    patch.object(helpers, "run", side_effect=run) as launch,
                    patch.object(
                        helpers,
                        "local_runtime_library",
                        return_value=self.root / "runtime",
                    ),
                ):
                    clock.now.return_value.astimezone.return_value = self.timestamp
                    arguments = (
                        [
                            "run-officer-dev",
                            "--reset-init",
                            str(self.config),
                            "debug",
                            "../pit",
                            "serve",
                            "-sqlite-path",
                            "chosen.db",
                        ]
                        if dev
                        else [
                            "run-officer",
                            "--reset-init",
                            str(self.config),
                            "serve",
                            "-sqlite-path",
                            "chosen.db",
                        ]
                    )
                    self.command(*arguments)
                    # Only the launch: no commit is looked up for an explicit path.
                    self.assertEqual(launch.call_count, 1)
                self.assertEqual(self.database.read_bytes(), b"per-commit data")
                self.assertEqual(self.release.read_bytes(), b"release data")
                for suffix in suffixes:
                    Path(f"{backup}{suffix}").unlink()

    def test_runtime_state_next_to_explicit_path_refuses_reset(self) -> None:
        # A release build writes officer-runtime.json, any other build the
        # non-release name; either one means an Officer has the file open.
        for state_name in ("officer-runtime.json", "officer-runtime.non-release.json"):
            with self.subTest(state=state_name):
                directory = self.root / f"chosen-{state_name}"
                directory.mkdir()
                chosen = directory / "officer.db"
                chosen.write_bytes(b"chosen data")
                (directory / state_name).write_text("{}", encoding="utf-8")
                with patch.object(helpers, "run") as run:
                    with self.assertRaisesRegex(SystemExit, "stop Officer"):
                        self.command(
                            "run-officer",
                            "--reset-init",
                            str(self.config),
                            "serve",
                            "-sqlite-path",
                            f"chosen-{state_name}/officer.db",
                        )
                    run.assert_not_called()
                self.assertEqual(chosen.read_bytes(), b"chosen data")
                self.assertEqual(list(directory.glob("*.backup-*")), [])

    def test_explicit_database_query_resets_the_file_and_preserves_launch_path(
        self,
    ) -> None:
        chosen = self.root / "chosen.db"
        original = f"{chosen}?cache=private"
        suffixes = ("", "-wal", "-shm", "-journal")
        backup = Path(f"{chosen}.backup-20261113T141516.123456+0200")
        for suffix in suffixes:
            Path(f"{chosen}{suffix}").write_bytes(f"chosen{suffix}".encode())

        def run(command: list[str], **_: object):
            self.assertEqual(
                command[1:],
                ["serve", "-sqlite-path", original, "-init", str(self.config)],
            )
            for suffix in suffixes:
                self.assertFalse(Path(f"{chosen}{suffix}").exists())
                self.assertEqual(
                    Path(f"{backup}{suffix}").read_bytes(),
                    f"chosen{suffix}".encode(),
                )
            return subprocess.CompletedProcess(command, 0)

        with (
            patch.object(helpers, "datetime") as clock,
            patch.object(helpers, "run", side_effect=run) as launch,
        ):
            clock.now.return_value.astimezone.return_value = self.timestamp
            self.command(
                "run-officer",
                "--reset-init",
                str(self.config),
                "serve",
                "-sqlite-path",
                original,
            )
            launch.assert_called_once()
        self.assertEqual(self.release.read_bytes(), b"release data")

    def test_explicit_non_file_paths_refuse_before_moving_or_launching(self) -> None:
        self.database.write_bytes(b"per-commit data")
        for original in (
            "",
            "?cache=private",
            ":memory:",
            ":memory:?cache=private",
            "file:chosen.db",
            "file:chosen.db?cache=private",
        ):
            with self.subTest(path=original), patch.object(helpers, "run") as run:
                with self.assertRaisesRegex(
                    SystemExit,
                    f"database path {re.escape(repr(original))} is not a file path",
                ):
                    if original == "":
                        with patch.object(helpers, "ROOT", self.root):
                            helpers.reset_serve_database(str(self.config), original)
                    else:
                        self.command(
                            "run-officer",
                            "--reset-init",
                            str(self.config),
                            "serve",
                            "-sqlite-path",
                            original,
                        )
                run.assert_not_called()
                self.assertEqual(self.release.read_bytes(), b"release data")
                self.assertEqual(self.database.read_bytes(), b"per-commit data")
                self.assertEqual(list(self.root.glob("*.backup-*")), [])

    def test_unsupported_serve_arguments_are_refused_before_moving_anything(
        self,
    ) -> None:
        self.database.write_bytes(b"current database")
        for serve_args in (
            ["migrate"],
            ["serve", "-x"],
            ["serve", "-sqlite-path"],
            ["serve", "-sqlite-path", ""],
            ["serve", "-sqlite-path=chosen.db"],
            ["serve", "-sqlite-path", "chosen.db", "extra"],
            ["serve", "extra", "-sqlite-path", "chosen.db"],
        ):
            with self.subTest(serve_args=serve_args):
                with patch.object(helpers, "run") as run:
                    with self.assertRaisesRegex(
                        SystemExit, r"serve \[-sqlite-path PATH\]"
                    ):
                        self.command(
                            "run-officer", "--reset-init", str(self.config), *serve_args
                        )
                    run.assert_not_called()
                self.assertEqual(self.database.read_bytes(), b"current database")
                self.assertEqual(list(self.root.glob("*.backup-*")), [])


class ServeRecipeTests(unittest.TestCase):
    def test_exported_argument_is_expanded_once(self) -> None:
        source = (helpers.ROOT / "justfile").read_text()
        constants = "\n".join(
            line
            for line in source.splitlines()
            if line.startswith(("arg_open :=", "arg_close :="))
        )
        value = "path with spaces \"quoted\" 'single' $HOME"
        with tempfile.TemporaryDirectory() as directory:
            recipe = Path(directory) / "justfile"
            recipe.write_text(
                constants
                + "\nprobe $value:\n"
                + '    "'
                + sys.executable
                + '" -c "import json,sys; print(json.dumps(sys.argv[1:]))" '
                + "{{ arg_open }}value{{ arg_close }}\n"
            )
            if not helpers.is_windows():
                result = subprocess.run(
                    ["just", "--justfile", str(recipe), "probe", value],
                    check=True,
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(json.loads(result.stdout), [value])
            windows = subprocess.run(
                [
                    "just",
                    "--justfile",
                    str(recipe),
                    "--dry-run",
                    'arg_open="%',
                    'arg_close=%"',
                    "probe",
                    "space %NAME% $value",
                ],
                check=True,
                capture_output=True,
                text=True,
            )
            self.assertIn('"%value%"', windows.stderr)
            self.assertNotIn("%NAME%", windows.stderr)

    def test_every_serve_recipe_forwards_sqlite_path_to_the_launcher(self) -> None:
        just = shutil.which("just")
        if just is None:
            self.fail("just is not on PATH; it is required to check the recipes")
        justfile = str(helpers.ROOT / "justfile")
        summary = subprocess.run(
            [just, "--justfile", justfile, "--summary"],
            cwd=helpers.ROOT,
            text=True,
            capture_output=True,
            check=True,
        )
        recipes = [
            name for name in summary.stdout.split() if name.startswith("run-serve")
        ]
        self.assertTrue(recipes, "no run-serve recipes found")
        database = "/path with space/officer.db"
        for recipe in recipes:
            with self.subTest(recipe=recipe):
                dry_run = subprocess.run(
                    [
                        just,
                        "--justfile",
                        justfile,
                        "--dry-run",
                        f"sqlite_path={database}",
                        recipe,
                    ],
                    cwd=helpers.ROOT,
                    text=True,
                    capture_output=True,
                    check=True,
                )
                launches = [
                    shlex.split(line)
                    for line in dry_run.stderr.splitlines()
                    if re.search(r"\brun-officer(-dev)?\b", line)
                ]
                self.assertEqual(len(launches), 1, dry_run.stderr)
                self.assertEqual(
                    launches[0][-3:],
                    [
                        "serve",
                        "-sqlite-path",
                        "%sqlite_path%" if helpers.is_windows() else "$sqlite_path",
                    ],
                )
                self.assertEqual("--reset-init" in launches[0], "reset" in recipe)


class RecipeTestCase(unittest.TestCase):
    def dump(self) -> dict[str, dict[str, object]]:
        just = shutil.which("just")
        if just is None:
            self.fail("just is not on PATH; it is required to check the recipes")
        # pipeline.just imports the justfile, so its dump holds the CI recipes too.
        dump = subprocess.run(
            [
                just,
                "--justfile",
                str(helpers.ROOT / "pipeline.just"),
                "--dump",
                "--dump-format",
                "json",
            ],
            cwd=helpers.ROOT,
            text=True,
            capture_output=True,
            check=True,
        )
        return json.loads(dump.stdout)

    def recipes(self) -> dict[str, dict[str, object]]:
        return self.dump()["recipes"]

    def reachable(self, recipes: dict[str, dict[str, object]], name: str) -> set[str]:
        seen: set[str] = set()
        pending = [name]
        while pending:
            current = pending.pop()
            if current in seen:
                continue
            seen.add(current)
            pending.extend(
                dependency["recipe"] for dependency in recipes[current]["dependencies"]
            )
        return seen

    def body_text(self, recipe: dict[str, object]) -> str:
        return "\n".join(
            "".join(part for part in line if isinstance(part, str))
            for line in recipe["body"]
        )

    def body_commands(self, recipe: dict[str, object]) -> Iterator[list]:
        punctuation = ";&|()"
        for line in recipe["body"]:
            expressions = {}
            text = ""
            for part in line:
                if isinstance(part, str):
                    if "\\" in part:
                        raise ValueError(
                            f"{recipe['name']}: cannot lex a literal backslash "
                            "in a recipe body with POSIX shlex"
                        )
                    text += part
                else:
                    # Keep each Just expression intact while splitting shell words.
                    token = f"\0{len(expressions)}\0"
                    (expression,) = part
                    expressions[token] = expression
                    text += token

            lexer = shlex.shlex(text, posix=True, punctuation_chars=punctuation)
            lexer.whitespace_split = True
            try:
                words = list(lexer)
            except ValueError as error:
                raise ValueError(f"{recipe['name']}: {error}") from error
            command = []
            for word in words:
                if word and not word.strip(punctuation):
                    if command:
                        yield command
                        command = []
                else:
                    if not command:
                        word = word.lstrip("@-")
                    command.append(expressions.get(word, word))
            if command:
                yield command

    def just_call(self, command: list) -> bool:
        return command[0] in ("just", ["call", "just_executable"])

    def variables(self, expression: object) -> set[str]:
        # The JSON dump nests a variable as ["variable", name] inside the
        # fragments of a body line, the arguments of a call and an assignment.
        found: set[str] = set()
        pending = [expression]
        while pending:
            node = pending.pop()
            if isinstance(node, list):
                if len(node) == 2 and node[0] == "variable":
                    found.add(node[1])
                else:
                    pending.extend(node)
        return found


class FrontendRecipeTests(RecipeTestCase):
    def test_parallel_lints_keep_npm_output_out_of_go_package_discovery(self) -> None:
        recipes = self.recipes()
        self.assertIn("parallel", recipes["lint-all"]["attributes"])
        self.assertTrue({"lint-go", "lint-js"} <= self.reachable(recipes, "lint-all"))
        self.assertIn(
            "ignore ./web/node_modules",
            (helpers.ROOT / "go.mod").read_text(encoding="utf-8").splitlines(),
        )

    # A whole word: the helper subcommand ensure-node is not the node binary.
    FRONTEND_TOOLCHAIN = re.compile(r"(?<![\w-])(?:npm|npx|node)(?![\w-])")
    INSTALL_RECIPE = "frontend-ci-install"
    MANUAL_LOCKFILE_REWRITERS = frozenset({"frontend-install"})
    # npm 11.19.1 docs: configuring-npm/package-lock-json.md and commands/npm-*.md.
    LOCKFILE_WRITING_SUBCOMMANDS = {
        "add",
        "ddp",
        "dedupe",
        "i",
        "in",
        "ins",
        "inst",
        "insta",
        "instal",
        "install",
        "install-test",
        "isnt",
        "isnta",
        "isntal",
        "isntall",
        "it",
        "link",
        "ln",
        "prune",
        "r",
        "remove",
        "rm",
        "shrinkwrap",
        "u",
        "udpate",
        "un",
        "uninstall",
        "unlink",
        "up",
        "update",
        "upgrade",
        "verison",
        "version",
    }

    @staticmethod
    def executable_name(word: str) -> str:
        return word.replace("\\", "/").rsplit("/", 1)[-1]

    def rewrites_lockfile(self, command: list, recipe_name: str) -> bool:
        while (
            command
            and isinstance(command[0], str)
            and re.match(r"[A-Za-z_][A-Za-z0-9_]*=", command[0])
        ):
            command = command[1:]
        if not command or not isinstance(command[0], str):
            return False

        executable = self.executable_name(command[0])
        command = command[1:]
        if executable in ("npx", "npx.cmd"):
            while (
                command and isinstance(command[0], str) and command[0].startswith("-")
            ):
                option = command[0]
                if option in ("-y", "--yes") or option.startswith("--package="):
                    command = command[1:]
                elif option in ("-p", "--package"):
                    command = command[2:]
                else:
                    self.fail(
                        f"{recipe_name}: unrecognised npx option {option!r}. "
                        "The parser must learn it."
                    )
            if not command or not isinstance(command[0], str):
                return False
            executable = self.executable_name(command[0])
            if re.fullmatch(r"npm@.+", executable):
                executable = "npm"
            command = command[1:]

        if executable not in ("npm", "npm.cmd"):
            return False
        while command and isinstance(command[0], str) and command[0].startswith("-"):
            option = command[0]
            if option == "--":
                command = command[1:]
                break
            if option in ("--prefix", "-C"):
                command = command[2:]
            elif option.startswith("--prefix="):
                command = command[1:]
            else:
                self.fail(
                    f"{recipe_name}: unrecognised npm option {option!r}. "
                    "The parser must learn it."
                )
        return (
            bool(command)
            and isinstance(command[0], str)
            and (
                command[0] in self.LOCKFILE_WRITING_SUBCOMMANDS
                or command[:2] == ["audit", "fix"]
            )
        )

    def lockfile_rewriters(self, recipes: dict[str, dict[str, object]]) -> set[str]:
        return {
            name
            for name, recipe in recipes.items()
            for command in self.body_commands(recipe)
            if self.rewrites_lockfile(command, name)
        }

    def test_lockfile_rewriting_install_is_only_invoked_by_name(self) -> None:
        recipes = self.recipes()
        manual_rewriters = self.MANUAL_LOCKFILE_REWRITERS
        self.assertSetEqual(
            self.lockfile_rewriters(recipes),
            manual_rewriters,
            "only manual install recipes may rewrite the frontend lockfile",
        )
        for name in sorted(recipes.keys() - manual_rewriters):
            with self.subTest(recipe=name):
                dependencies = self.reachable(recipes, name) - {name}
                installers = sorted(dependencies & manual_rewriters)
                self.assertFalse(
                    installers,
                    f"{name} depends on {', '.join(installers)}, "
                    "which may rewrite the frontend lockfile",
                )
                for command in self.body_commands(recipes[name]):
                    if (
                        self.just_call(command)
                        and len(command) > 1
                        and isinstance(command[1], str)
                    ):
                        self.assertNotIn(
                            command[1],
                            manual_rewriters,
                            f"{name} invokes {command[1]}, "
                            "which may rewrite the frontend lockfile",
                        )

    def test_every_recipe_running_the_frontend_toolchain_installs_its_dependencies(
        self,
    ) -> None:
        recipes = self.recipes()
        self.assertIn(self.INSTALL_RECIPE, recipes)
        users = [
            name
            for name, recipe in recipes.items()
            if name not in self.MANUAL_LOCKFILE_REWRITERS
            and self.FRONTEND_TOOLCHAIN.search(self.body_text(recipe))
        ]
        self.assertTrue(users, "no recipe runs the frontend toolchain")
        for name in users:
            with self.subTest(recipe=name):
                self.assertIn(
                    self.INSTALL_RECIPE,
                    self.reachable(recipes, name),
                    f"{name} runs node, npm or npx without installing the "
                    f"frontend dependencies from the lockfile first",
                )


class PythonToolRecipeTests(RecipeTestCase):
    INSTALL_RECIPE = "install-python-tools"
    SHELL_QUOTES = re.compile(r'''\\.|'[^']*'|"(?:[^"\\]|\\.)*"''')

    def uses_path(self, expression: object, paths: set[str]) -> bool:
        if not isinstance(expression, list):
            return False
        if expression[0] == "call" and expression[1] in (
            "justfile_directory",
            "justfile_dir",
        ):
            return True
        if expression[0] == "variable":
            return expression[1] in paths
        return any(self.uses_path(part, paths) for part in expression[1:])

    def path_variables(self, assignments: dict[str, dict[str, object]]) -> set[str]:
        paths = {"python"}
        while True:
            derived = {
                name
                for name, assignment in assignments.items()
                if self.uses_path(assignment["value"], paths)
            }
            if derived <= paths:
                return paths
            paths.update(derived)

    def test_posix_quoting_is_unreachable_from_cmd(self) -> None:
        def check(value: object) -> None:
            if isinstance(value, dict):
                for child in value.values():
                    check(child)
            if not isinstance(value, list):
                return
            if value[:2] == ["if", ["==", ["call", "os_family"], "windows"]]:
                check(value[2])
                if isinstance(value[3], list) and value[3][:2] == ["call", "quote"]:
                    self.assertEqual(
                        value[2],
                        ["concatenate", '"', ["concatenate", value[3][2], '"']],
                    )
                return
            self.assertNotEqual(value[:2], ["call", "quote"], value)
            for child in value:
                check(child)

        dump = self.dump()
        for section in ("assignments", "recipes"):
            for name, value in dump[section].items():
                with self.subTest(section=section, name=name):
                    check(value)

    def test_recipe_path_interpolations_are_quoted(self) -> None:
        dump = self.dump()
        paths = self.path_variables(dump["assignments"])
        path_count = 0
        for name, recipe in dump["recipes"].items():
            # A recipe parameter shadows any assignment of the same name.
            recipe_paths = paths - {
                parameter["name"] for parameter in recipe["parameters"]
            }
            for line_number, line in enumerate(recipe["body"], start=1):
                # Only literal fragments determine the quote boundaries.
                text = ""
                interpolations = []
                for fragment in line:
                    if isinstance(fragment, str):
                        text += fragment
                    else:
                        (expression,) = fragment
                        if self.uses_path(expression, recipe_paths):
                            interpolations.append((len(text), expression))
                        text += "x"
                spans = [
                    match.span()
                    for match in self.SHELL_QUOTES.finditer(text)
                    if match[0].startswith('"')
                ]
                for offset, expression in interpolations:
                    path_count += 1
                    with self.subTest(recipe=name, line=line_number):
                        self.assertTrue(
                            any(start < offset < end for start, end in spans),
                            f"{name} body line {line_number}: {expression!r} "
                            "needs double quotes",
                        )
        self.assertGreater(path_count, 0, "no recipe path interpolations found")
        recipe = dump["recipes"]["docker-build"]
        tag = next(p for p in recipe["parameters"] if p["name"] == "tag")
        self.assertTrue(tag["export"])
        body = repr(recipe["body"])
        self.assertIn("arg_open", body)
        self.assertIn("arg_close", body)
        self.assertNotIn("['variable', 'tag']", body)

    def venv_variables(self, assignments: dict[str, dict[str, object]]) -> set[str]:
        # The venv exists only once install-python-tools has run, so every
        # variable that names something inside it is a venv tool.
        found = {"venv_dir", "venv_bin"}
        grown = True
        while grown:
            grown = False
            for name, assignment in assignments.items():
                if name not in found and self.variables(assignment["value"]) & found:
                    found.add(name)
                    grown = True
        return found

    def test_every_recipe_running_a_venv_tool_installs_the_venv(self) -> None:
        dump = self.dump()
        recipes = dump["recipes"]
        self.assertIn(self.INSTALL_RECIPE, recipes)
        venv = self.venv_variables(dump["assignments"])
        self.assertLess({"venv_dir", "venv_bin"}, venv)
        users = [
            name
            for name, recipe in recipes.items()
            if self.variables(recipe["body"]) & venv
        ]
        self.assertTrue(users, "no recipe runs a venv tool")
        for name in users:
            with self.subTest(recipe=name):
                self.assertIn(
                    self.INSTALL_RECIPE,
                    self.reachable(recipes, name),
                    f"{name} runs a venv interpreter or tool without creating "
                    f"the venv first",
                )


class LocalPitRecipeTests(RecipeTestCase):
    def test_debug_recipe_preserves_checkout_and_compiler_flags(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            probe = Path(directory) / "probe.py"
            probe.write_text(
                "import json, sys\nprint(json.dumps(sys.argv[1:]))\n", encoding="utf-8"
            )
            checkout = "SDK path | with spaces"
            result = subprocess.run(
                [
                    "just",
                    "python=" + sys.executable,
                    f'just_helper="{probe.as_posix()}"',
                    "test-go-debug-dev",
                    checkout,
                ],
                cwd=helpers.ROOT,
                text=True,
                capture_output=True,
                check=True,
            )
            library, test = map(json.loads, result.stdout.splitlines())
            self.assertEqual(library, ["dylib-dev", "debug", checkout])
            self.assertEqual(
                test[:5], ["go-dev", "debug", checkout, "test", "-gcflags=all=-N -l"]
            )

    def test_go_and_tool_arguments_reach_the_process_verbatim(self) -> None:
        flags = ["-run", "Order|Report", "-gcflags=all=-N", "-l", "'literal'"]
        for helper, command in (("go", ["test"]), ("go-tool", ["lint"])):
            with (
                self.subTest(helper=helper),
                patch.object(sys, "argv", ["helper", helper, *command, *flags]),
                patch.object(helpers, "go_env", return_value={}),
                patch.object(helpers, "run") as run,
            ):
                helpers.main()
                prefix = ["go"] if helper == "go" else []
                run.assert_called_once_with([*prefix, *command, *flags], env={})

    def test_go_against_local_pit_builds_the_library_first(self) -> None:
        recipes = self.recipes()
        subjects = 0
        for name, recipe in recipes.items():
            if "pit_checkout_arg" in self.variables(recipe["body"]):
                with self.subTest(recipe=name):
                    self.assertIn(
                        "pit_checkout",
                        [p["name"] for p in recipe["parameters"] if p["export"]],
                    )
            for command in self.body_commands(recipe):
                if (
                    len(command) < 3
                    or command[1]
                    not in (["variable", "just_helper"], "scripts/just_helpers.py")
                    or command[2] not in ("go-dev", "go-tool-dev")
                ):
                    continue
                subjects += 1
                with self.subTest(recipe=name):
                    mode, *arguments = command[3:]
                    self.assertIn(mode, ("debug", "release"))
                    self.assertTrue(arguments, f"{name} must pass a checkout to Go")
                    self.assertEqual(arguments[0], ["variable", "pit_checkout_arg"])
                    library_recipe = f"dylib-{mode}-dev"
                    libraries = [
                        dependency["arguments"]
                        for dependency in recipe["dependencies"][: recipe["priors"]]
                        if dependency["recipe"] == library_recipe
                    ]
                    self.assertTrue(
                        libraries,
                        f"{name} must list {library_recipe} as a direct prior "
                        "before running Go",
                    )
                    self.assertIn(
                        ["variable", "pit_checkout"],
                        [args[0] for args in libraries if args],
                        f"{name} must build {library_recipe} with the same checkout",
                    )
        self.assertGreater(subjects, 0, "no recipe runs Go with a fixed local Pit mode")


class SignOffTests(unittest.TestCase):
    @unittest.skipIf(helpers.is_windows(), "Sign-off workflow runs on Ubuntu")
    def test_merge_and_dependabot_exceptions_are_narrow(self) -> None:
        workflow = (helpers.ROOT / ".github/workflows/ci.yml").read_text()
        script = workflow[workflow.index("          set -euo pipefail") :]
        script = script[
            : script.index('          exit "$status"') + len('          exit "$status"')
        ]
        script = "\n".join(line[10:] for line in script.splitlines())
        bot = "dependabot[bot] <49699333+dependabot[bot]@users.noreply.github.com>"
        for author, trailer, expected in (
            ("Human <human@example.com>", "Human <human@example.com>", 0),
            ("Human <human@example.com>", "", 1),
            (bot, "different sign-off", 0),
            ("other[bot] <other@example.com>", "", 1),
            ("dependabot[bot] <other@example.com>", "", 1),
        ):
            with self.subTest(author=author, trailer=trailer):
                env = dict(
                    os.environ,
                    BASE="base",
                    HEAD_SHA="head",
                    TEST_AUTHOR=author,
                    TEST_TRAILER=trailer,
                )
                stub = r"""git() {
 if [ "$1" = rev-list ]; then
  [ "$2" = --no-merges ] || return 2
  echo contribution
 elif [ "$3" = "--format=%an <%ae>" ]; then
  printf '%s\n' "$TEST_AUTHOR"
 else
  printf '%s\n' "$TEST_TRAILER"
 fi
}
"""
                result = subprocess.run(
                    ["bash", "-c", stub + script],
                    env=env,
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(result.returncode, expected, result.stderr)


class CIRecipeTests(RecipeTestCase):
    def test_ci_invokes_every_aggregate_and_runs_python_tests(self) -> None:
        recipes = self.recipes()
        aggregates = {name for name in recipes if name.startswith("ci-")}
        workflow = (helpers.ROOT / ".github/workflows/ci.yml").read_text(
            encoding="utf-8"
        )
        invoked = set(
            re.findall(
                r"^\s*(?:run:\s+)?just\s+--justfile\s+pipeline\.just\s+(ci-[\w-]+)\b",
                workflow,
                re.MULTILINE,
            )
        )
        missing = sorted(aggregates - invoked)
        self.assertFalse(missing, f"CI does not invoke: {', '.join(missing)}")
        self.assertTrue(
            any("test-python" in self.reachable(recipes, name) for name in aggregates),
            "no CI aggregate depends on test-python",
        )


class FrontendInstallTests(unittest.TestCase):
    def setUp(self) -> None:
        self.helper_source = Path(helpers.__file__).resolve()
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.web = self.root / "web"
        self.web.mkdir()
        (self.web / "package.json").write_text(
            '{"name": "web", "version": "1.0.0"}\n', encoding="utf-8"
        )
        self.lockfile = self.web / "package-lock.json"
        self.lockfile.write_text('{"lockfileVersion": 3}\n', encoding="utf-8")
        self.versions = self.root / ".github" / "ci-versions.env"
        self.versions.parent.mkdir()
        self.versions.write_text("CI_NODE=22.1.0\n", encoding="utf-8")
        # The project-local runtime ensure-node installs, with a real npm file.
        self.node_dir = self.root / "node"
        self.node_bin_dir = helpers.node_executable(self.node_dir).parent
        self.node_bin_dir.mkdir(parents=True)
        self.npm = self.node_bin_dir / ("npm.cmd" if helpers.is_windows() else "npm")
        self.npm.write_text("", encoding="utf-8")
        self.npm.chmod(0o755)

    def install(self, side_effect: object = None) -> Mock:
        parser = helpers.build_parser()
        args = parser.parse_args(["frontend-ci-install", str(self.node_dir)])
        with (
            patch.object(helpers, "ROOT", self.root),
            patch.object(helpers, "run", side_effect=side_effect) as run,
            contextlib.redirect_stdout(io.StringIO()),
        ):
            args.func(args)
        return run

    def npm_ci(
        self, command: list[str], cwd: Path | None = None, *, pass_fds: tuple = ()
    ) -> None:
        self.assertEqual(command[1:], ["ci"])
        self.assertTrue(Path(command[0]).samefile(self.npm), command[0])
        (self.web / "node_modules").mkdir(exist_ok=True)
        (self.web / "node_modules" / ".package-lock.json").write_text(
            '{"lockfileVersion": 3, "packages": {}}\n', encoding="utf-8"
        )

    def assert_npm_ci_ran(self, run: Mock) -> None:
        run.assert_called_once()
        command, options = run.call_args
        self.assertEqual(command[0][1:], ["ci"])
        self.assertTrue(Path(command[0][0]).samefile(self.npm), command[0][0])
        self.assertEqual(options["cwd"], self.web)
        self.assertEqual(len(options["pass_fds"]), 0 if helpers.is_windows() else 1)
        self.assertEqual(set(options), {"cwd", "pass_fds"})

    def test_nothing_installed_runs_npm_ci_in_web_then_skips_the_next_call(
        self,
    ) -> None:
        run = self.install(side_effect=self.npm_ci)
        self.assert_npm_ci_ran(run)

        run = self.install(side_effect=self.npm_ci)
        run.assert_not_called()

    def test_a_lockfile_changed_after_an_install_runs_npm_ci_again(self) -> None:
        self.install(side_effect=self.npm_ci)
        self.lockfile.write_text('{"lockfileVersion": 3, "packages": {}}\n')

        self.assert_npm_ci_ran(self.install(side_effect=self.npm_ci))

    def test_a_package_json_changed_after_an_install_runs_npm_ci_again(self) -> None:
        self.install(side_effect=self.npm_ci)
        (self.web / "package.json").write_text(
            '{"name": "web", "version": "1.0.1"}\n', encoding="utf-8"
        )

        self.assert_npm_ci_ran(self.install(side_effect=self.npm_ci))

    def test_a_node_version_changed_after_an_install_runs_npm_ci_again(self) -> None:
        self.install(side_effect=self.npm_ci)
        self.versions.write_text("CI_NODE=22.2.0\n", encoding="utf-8")

        self.assert_npm_ci_ran(self.install(side_effect=self.npm_ci))

    def test_wiped_node_modules_runs_npm_ci_again(self) -> None:
        self.install(side_effect=self.npm_ci)
        shutil.rmtree(self.web / "node_modules")

        self.assert_npm_ci_ran(self.install(side_effect=self.npm_ci))

    def test_changed_installed_tree_runs_npm_ci_again(self) -> None:
        self.install(side_effect=self.npm_ci)
        (self.web / "node_modules" / ".package-lock.json").write_text(
            '{"lockfileVersion": 3, "packages": {"extra": {}}}\n', encoding="utf-8"
        )

        self.assert_npm_ci_ran(self.install(side_effect=self.npm_ci))

    def test_missing_hidden_lockfile_runs_npm_ci_again(self) -> None:
        self.install(side_effect=self.npm_ci)
        (self.web / "node_modules" / ".package-lock.json").unlink()

        self.assert_npm_ci_ran(self.install(side_effect=self.npm_ci))

    def test_successful_npm_ci_without_hidden_lockfile_fails_without_a_stamp(
        self,
    ) -> None:
        def missing_lockfile(command: list[str], **options: object) -> None:
            self.npm_ci(command, **options)
            (self.web / "node_modules" / ".package-lock.json").unlink()

        hidden_lockfile = self.web / "node_modules" / ".package-lock.json"
        with self.assertRaisesRegex(SystemExit, re.escape(str(hidden_lockfile))):
            self.install(side_effect=missing_lockfile)
        self.assertFalse(
            (self.web / "node_modules" / helpers.FRONTEND_INSTALL_STAMP).exists()
        )

    def test_failed_npm_ci_propagates_and_records_no_install(self) -> None:
        failure = subprocess.CalledProcessError(1, [str(self.npm), "ci"])

        def fail(command: list[str], **options: object) -> None:
            (self.web / "node_modules").mkdir(exist_ok=True)
            raise failure

        with self.assertRaises(subprocess.CalledProcessError):
            self.install(side_effect=fail)
        self.assertEqual(list((self.web / "node_modules").iterdir()), [])

        self.assert_npm_ci_ran(self.install(side_effect=self.npm_ci))

    def test_missing_project_npm_fails_naming_the_runtime_directory(self) -> None:
        self.npm.unlink()

        with self.assertRaisesRegex(
            SystemExit, f"npm in {re.escape(str(self.node_bin_dir))}"
        ):
            self.install()
        self.assertFalse((self.web / "node_modules").exists())

    def test_windows_lock_errors_propagate(self) -> None:
        for failures in (
            [OSError(errno.EBADF, "bad descriptor")],
            [OSError(errno.EACCES, "busy"), OSError(errno.EINVAL, "invalid lock")],
        ):
            with self.subTest(failures=failures):
                locking = Mock(side_effect=failures)
                msvcrt = types.SimpleNamespace(
                    locking=locking, LK_NBLCK=1, LK_LOCK=2, LK_UNLCK=3
                )
                with (
                    patch.object(helpers, "ROOT", self.root),
                    patch.object(helpers, "is_windows", return_value=True),
                    patch.object(errno, "EDEADLOCK", 36, create=True),
                    patch.dict(sys.modules, {"msvcrt": msvcrt}),
                    contextlib.redirect_stdout(io.StringIO()) as output,
                    self.assertRaises(OSError) as raised,
                    helpers.frontend_install_lock(),
                ):
                    self.fail("invalid lock acquired")
                self.assertIs(raised.exception, failures[-1])
                self.assertEqual(locking.call_count, len(failures))
                if len(failures) == 1:
                    self.assertEqual(output.getvalue(), "")

    def test_windows_lock_retries_contention(self) -> None:
        locking = Mock(
            side_effect=[
                OSError(errno.EACCES, "busy"),
                OSError(36, "busy"),
                None,
                None,
            ]
        )
        msvcrt = types.SimpleNamespace(
            locking=locking, LK_NBLCK=1, LK_LOCK=2, LK_UNLCK=3
        )
        with (
            patch.object(helpers, "ROOT", self.root),
            patch.object(helpers, "is_windows", return_value=True),
            patch.object(errno, "EDEADLOCK", 36, create=True),
            patch.dict(sys.modules, {"msvcrt": msvcrt}),
            contextlib.redirect_stdout(io.StringIO()) as output,
            helpers.frontend_install_lock() as fd,
        ):
            self.assertGreaterEqual(fd, 0)
        self.assertIn("Waiting for another frontend install", output.getvalue())
        self.assertEqual(
            [call.args[1] for call in locking.call_args_list], [1, 2, 2, 3]
        )

    def test_concurrent_processes_install_once_and_stamp_the_complete_tree(
        self,
    ) -> None:
        self.concurrent_install(kill_helper=False)

    @unittest.skipIf(
        helpers.is_windows(), "Windows byte-range locks do not survive the helper"
    )
    def test_orphaned_npm_keeps_lock_until_install_finishes(self) -> None:
        self.concurrent_install(kill_helper=True)

    @unittest.skipIf(
        helpers.is_windows(), "Windows byte-range locks do not survive the helper"
    )
    def test_npm_grandchild_keeps_lock_after_helper_unwinds(self) -> None:
        self.concurrent_install(kill_helper=False, orphan_grandchild=True)

    def concurrent_install(
        self, *, kill_helper: bool, orphan_grandchild: bool = False
    ) -> None:
        script = self.root / "scripts" / "just_helpers.py"
        script.parent.mkdir()
        shutil.copyfile(self.helper_source, script)
        fake = self.node_bin_dir / "fake_npm.py"
        fake.write_text(
            f"#!{sys.executable}\n"
            "import os, pathlib, shutil, time\n"
            "web = pathlib.Path.cwd()\n"
            "log = web / 'invocations.log'\n"
            "number = (len(log.read_text().splitlines()) // 2 + 1\n"
            "          if log.exists() else 1)\n"
            "with log.open('a') as output:\n"
            "    output.write(f'start {number}\\n')\n"
            "print('npm rebuilding', flush=True)\n"
            f"if {orphan_grandchild!r} and number == 1:\n"
            "    ready, notify = os.pipe()\n"
            "    if os.fork():\n"
            "        os.close(notify)\n"
            "        os.read(ready, 1)\n"
            "        os._exit(1)\n"
            "    os.close(ready)\n"
            "    os.write(notify, b'1')\n"
            "    os.close(notify)\n"
            "while not (web / 'continue-install').exists():\n"
            "    time.sleep(0.01)\n"
            "modules = web / 'node_modules'\n"
            "if modules.exists():\n"
            "    shutil.rmtree(modules)\n"
            "modules.mkdir()\n"
            "for index in range(8):\n"
            "    (modules / f'part-{index}').write_text(str(index))\n"
            "(modules / '.package-lock.json').write_text('{}\\n')\n"
            "with log.open('a') as output:\n"
            "    output.write(f'end {number}\\n')\n",
            encoding="utf-8",
        )
        if helpers.is_windows():
            self.npm.write_text(f'@"{sys.executable}" "{fake}" %*\n')
        else:
            shutil.copyfile(fake, self.npm)
            self.npm.chmod(0o755)
        command = [
            sys.executable,
            str(script),
            "frontend-ci-install",
            str(self.node_dir),
        ]
        processes = []
        readers = []
        outputs = []
        release = self.web / "continue-install"
        log = self.web / "invocations.log"

        def start() -> queue.Queue[str]:
            process = subprocess.Popen(
                command,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                text=True,
            )
            processes.append(process)
            lines = queue.Queue()

            def read() -> None:
                for line in process.stdout:
                    outputs.append(line)
                    lines.put(line)

            reader = threading.Thread(target=read, daemon=True)
            reader.start()
            readers.append(reader)
            return lines

        try:
            first = start()
            self.assertEqual(first.get(timeout=30), "npm rebuilding\n")
            if kill_helper:
                processes[0].kill()
                processes[0].wait(timeout=30)
            elif orphan_grandchild:
                self.assertNotEqual(processes[0].wait(timeout=30), 0)
            second = start()
            self.assertEqual(
                second.get(timeout=30),
                "Waiting for another frontend install to finish ...\n",
            )
            self.assertEqual(log.read_text().splitlines(), ["start 1"])
            release.touch()
            for index, process in enumerate(processes):
                process.wait(timeout=30)
                if not ((kill_helper or orphan_grandchild) and index == 0):
                    self.assertEqual(process.returncode, 0, "".join(outputs))
        finally:
            release.touch()
            for process in processes:
                if process.poll() is None:
                    process.kill()
                process.wait(timeout=30)
            for reader in readers:
                reader.join(timeout=30)
                self.assertFalse(reader.is_alive(), "npm did not finish")
            for process in processes:
                process.stdout.close()

        expected_log = ["start 1", "end 1"]
        if kill_helper or orphan_grandchild:
            expected_log += ["start 2", "end 2"]
        self.assertEqual(log.read_text().splitlines(), expected_log)
        for index in range(8):
            self.assertEqual(
                (self.web / "node_modules" / f"part-{index}").read_text(), str(index)
            )
        hidden_lockfile = self.web / "node_modules" / ".package-lock.json"
        stamp = self.web / "node_modules" / helpers.FRONTEND_INSTALL_STAMP
        expected = "\n".join(
            [
                helpers.sha256_file(self.web / "package.json"),
                helpers.sha256_file(self.lockfile),
                "22.1.0",
                f"{sys.platform} {helpers.platform.machine()}",
                helpers.sha256_file(hidden_lockfile),
            ]
        )
        self.assertEqual(stamp.read_text(), expected)
        self.assertIn("Waiting for another frontend install", "".join(outputs))
        self.install(side_effect=self.npm_ci).assert_not_called()


if __name__ == "__main__":
    unittest.main()
