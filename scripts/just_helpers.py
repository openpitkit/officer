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

"""Cross-platform helpers for Officer just recipes."""

from __future__ import annotations

import argparse
import atexit
import base64
import errno
import hashlib
import http.client
import io
import json
import os
import platform
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.error
import urllib.request
import zipfile
from collections.abc import Iterator, Sequence
from contextlib import contextmanager
from datetime import datetime
from pathlib import Path
from typing import Any, NoReturn

ROOT = Path(__file__).resolve().parents[1]
BUILD_MODES = {"debug", "release"}
# Covers the image's HEALTHCHECK start period and retries, under emulation too.
DOCKER_START_TIMEOUT_SECONDS = 180
SERVE_CONTAINER_PORT = "8787/tcp"
NODE_DIST_URL = "https://nodejs.org/dist"
# The Python tools .venv must hold, each with the file that pins its version.
PYTHON_TOOL_PINS = (
    ("semgrep", ROOT / "checks" / "semgrep" / "requirements.txt"),
    ("ruff", ROOT / "requirements.txt"),
)
# Written into web/node_modules once `npm ci` has installed from the lockfile.
FRONTEND_INSTALL_STAMP = ".officer-lockfile-stamp"
# The swagger-ui-dist release /docs serves and the npm registry integrity of
# its tarball. A refresh changes both and runs `just vendor-swagger-ui`.
SWAGGER_UI_VERSION = "5.33.2"
SWAGGER_UI_INTEGRITY = (
    "sha512-MyrWX06zkJRYPnIau8Qj8F6KfzS+Qj8D9AR36vCWkkC9ts1r1DYF84apgCvZBzO2Wzm7G7loCd5VS"
    "+4JLWoyLQ=="
)
RELEASE_NOTES = "RELEASE_NOTES.md"
# A stable X.Y.Z or a release candidate X.Y.Z-rc.N, without the tag's v.
RELEASE_VERSION = re.compile(
    r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?"
)
RELEASE_KINDS = ("major", "minor", "patch")
STABLE_RELEASE_TAG = re.compile(r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)")
_WINDOWS_CGO_COMPILER_COMMANDS: dict[tuple[str, ...], str] = {}
_WINDOWS_CGO_WRAPPER_DIRS: set[Path] = set()


def _cleanup_windows_cgo_wrapper_dirs() -> None:
    for wrapper_dir in list(_WINDOWS_CGO_WRAPPER_DIRS):
        shutil.rmtree(wrapper_dir, ignore_errors=True)
    _WINDOWS_CGO_WRAPPER_DIRS.clear()
    _WINDOWS_CGO_COMPILER_COMMANDS.clear()


atexit.register(_cleanup_windows_cgo_wrapper_dirs)


def is_windows() -> bool:
    return os.name == "nt"


def build_mode(value: str) -> str:
    if value not in BUILD_MODES:
        modes = ", ".join(sorted(BUILD_MODES))
        raise SystemExit(f"unsupported build mode {value!r}; expected one of: {modes}")
    return value


def run(
    args: Sequence[str],
    *,
    cwd: Path | None = None,
    env: dict[str, str] | None = None,
    capture: bool = False,
    pass_fds: Sequence[int] = (),
    timeout: float | None = None,
) -> subprocess.CompletedProcess[str]:
    command = list(args)
    if not command:
        raise SystemExit("missing executable: empty command")
    try:
        return subprocess.run(
            command,
            cwd=cwd or ROOT,
            env=env,
            check=True,
            text=True,
            stdout=subprocess.PIPE if capture else None,
            stderr=subprocess.PIPE if capture else None,
            pass_fds=pass_fds,
            timeout=timeout,
        )
    except subprocess.TimeoutExpired as exc:
        raise SystemExit(f"{command[0]} timed out after {exc.timeout}s") from None
    except FileNotFoundError as exc:
        executable = command[0] if command else str(exc.filename)
        raise SystemExit(
            f"missing executable: {executable}; install it or add it to PATH"
        ) from None


def clean_cli_value(value: object) -> object:
    if (
        isinstance(value, str)
        and len(value) >= 2
        and value[0] == value[-1]
        and value[0] in {'"', "'"}
    ):
        return value[1:-1]
    if isinstance(value, list):
        return [clean_cli_value(item) for item in value]
    return value


def clean_cli_args(args: argparse.Namespace) -> argparse.Namespace:
    for name, value in vars(args).items():
        if name not in {"pit_checkout", "go_args", "tool_args"}:
            setattr(args, name, clean_cli_value(value))
    return args


def runtime_library_name() -> str:
    if sys.platform == "darwin":
        return "libopenpit_ffi.dylib"
    if is_windows():
        return "openpit_ffi.dll"
    if sys.platform.startswith("linux"):
        return "libopenpit_ffi.so"
    raise SystemExit(f"unsupported OS for OpenPit runtime lookup: {sys.platform}")


def officer_binary() -> str:
    return "pit-officer.exe" if is_windows() else "pit-officer"


def resolve_checkout(path: str) -> Path:
    checkout = Path(path).expanduser()
    if not checkout.is_absolute():
        checkout = ROOT / checkout
    return checkout.resolve()


def local_runtime_library(pit_checkout: str, mode: str = "release") -> Path:
    profile = build_mode(mode)
    pit_dir = resolve_checkout(pit_checkout)
    runtime = pit_dir / "target" / profile / runtime_library_name()
    if runtime.is_file():
        return runtime
    candidates = sorted(pit_dir.glob(f"target/*/{profile}/{runtime_library_name()}"))
    if candidates:
        return candidates[0]
    raise SystemExit(f"OpenPit runtime library was not found under {pit_dir}/target")


def command_export_ci_env(_: argparse.Namespace) -> None:
    github_env = os.environ.get("GITHUB_ENV")
    if not github_env:
        raise SystemExit("GITHUB_ENV is not set")
    versions = ROOT / ".github" / "ci-versions.env"
    if not versions.is_file():
        raise SystemExit(f"{versions} not found")
    lines = [
        line
        for line in versions.read_text(encoding="utf-8").splitlines()
        if line.strip() and not line.lstrip().startswith("#")
    ]
    with Path(github_env).open("a", encoding="utf-8", newline="\n") as file:
        for line in lines:
            file.write(f"{line}\n")


def ci_version(name: str) -> str:
    versions = ROOT / ".github" / "ci-versions.env"
    if not versions.is_file():
        raise SystemExit(f"{versions} not found; expected CI version pins")
    for line in versions.read_text(encoding="utf-8").splitlines():
        key, separator, value = line.partition("=")
        if separator and key == name:
            return value.strip()
    raise SystemExit(f"{name} not found in {versions}")


def node_platform() -> str:
    platforms = {
        "Darwin": "darwin",
        "Linux": "linux",
        "Windows": "win",
    }
    try:
        return platforms[platform.system()]
    except KeyError:
        raise SystemExit(
            f"unsupported platform for project-local Node.js: {platform.system()}"
        ) from None


def node_arch() -> str:
    machine = platform.machine().lower()
    architectures = {
        "amd64": "x64",
        "x86_64": "x64",
        "aarch64": "arm64",
        "arm64": "arm64",
    }
    try:
        return architectures[machine]
    except KeyError:
        raise SystemExit(
            f"unsupported architecture for project-local Node.js: {machine}"
        ) from None


def node_archive_name(version: str) -> str:
    if not re.fullmatch(r"\d+\.\d+\.\d+", version):
        raise SystemExit(f"invalid CI_NODE version: {version!r}")
    platform_name = node_platform()
    extension = "zip" if platform_name == "win" else "tar.xz"
    return f"node-v{version}-{platform_name}-{node_arch()}.{extension}"


def node_executable(node_dir: Path) -> Path:
    if is_windows():
        return node_dir / "node.exe"
    return node_dir / "bin" / "node"


def node_runtime_version(node_dir: Path) -> str | None:
    executable = node_executable(node_dir)
    if not executable.is_file():
        return None
    try:
        result = subprocess.run(
            [str(executable), "--version"],
            check=True,
            text=True,
            capture_output=True,
        )
    except (OSError, subprocess.CalledProcessError):
        return None
    match = re.fullmatch(r"v?(\d+\.\d+\.\d+)", result.stdout.strip())
    return match.group(1) if match is not None else None


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as file:
        for chunk in iter(lambda: file.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def download(url: str, destination: Path) -> None:
    request = urllib.request.Request(
        url,
        headers={"User-Agent": "pit-officer-project-node-bootstrap"},
    )
    try:
        with (
            urllib.request.urlopen(request, timeout=60) as response,
            destination.open("wb") as output,
        ):
            shutil.copyfileobj(response, output)
    except urllib.error.URLError as exc:
        raise SystemExit(f"could not download {url}: {exc.reason}") from None


def node_archive_sha256(checksums: Path, archive_name: str) -> str:
    for line in checksums.read_text(encoding="utf-8").splitlines():
        digest, separator, filename = line.partition("  ")
        if separator and filename == archive_name:
            if re.fullmatch(r"[0-9a-f]{64}", digest):
                return digest
            break
    raise SystemExit(f"checksum for {archive_name} was not found")


def extract_node_archive(archive: Path, destination: Path) -> Path:
    destination.mkdir()
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive) as package:
            package.extractall(destination)
    else:
        with tarfile.open(archive, "r:xz") as package:
            if sys.version_info >= (3, 12):
                package.extractall(destination, filter="data")
            else:
                package.extractall(destination)
    roots = [path for path in destination.iterdir() if path.is_dir()]
    if len(roots) != 1:
        raise SystemExit(f"unexpected Node.js archive layout in {archive.name}")
    return roots[0]


def install_node_runtime(node_dir: Path, version: str) -> None:
    archive_name = node_archive_name(version)
    release_url = f"{NODE_DIST_URL}/v{version}"
    node_dir.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(
        prefix="pit-officer-node-", dir=node_dir.parent
    ) as temp_dir_string:
        temp_dir = Path(temp_dir_string)
        archive = temp_dir / archive_name
        checksums = temp_dir / "SHASUMS256.txt"
        download(f"{release_url}/{archive_name}", archive)
        download(f"{release_url}/SHASUMS256.txt", checksums)
        expected_sha256 = node_archive_sha256(checksums, archive_name)
        actual_sha256 = sha256_file(archive)
        if actual_sha256 != expected_sha256:
            raise SystemExit(
                f"checksum mismatch for {archive_name}: "
                f"expected {expected_sha256}, got {actual_sha256}"
            )
        extracted = extract_node_archive(archive, temp_dir / "extracted")
        backup = node_dir.with_name(f"{node_dir.name}.previous")
        if backup.exists():
            shutil.rmtree(backup)
        if node_dir.exists():
            node_dir.replace(backup)
        try:
            extracted.replace(node_dir)
            installed = node_runtime_version(node_dir)
            if installed != version:
                raise SystemExit(
                    f"project-local Node.js installation expected {version}, got "
                    f"{installed or 'an unreadable runtime'}"
                )
        except BaseException:
            if node_dir.exists():
                shutil.rmtree(node_dir)
            if backup.exists():
                backup.replace(node_dir)
            raise
        else:
            if backup.exists():
                shutil.rmtree(backup)


def command_ensure_node(args: argparse.Namespace) -> None:
    expected = ci_version("CI_NODE")
    node_dir = Path(args.node_dir)
    installed = node_runtime_version(node_dir)
    if installed == expected:
        print(f"Node.js {expected}: project-local runtime is current")
        return
    action = "installing" if installed is None else f"upgrading from {installed}"
    print(f"Node.js {expected}: {action} project-local runtime")
    install_node_runtime(node_dir, expected)
    print(f"Node.js {expected}: project-local runtime installed")


def pinned_version(requirements: Path, package: str) -> str:
    try:
        lines = requirements.read_text(encoding="utf-8").splitlines()
    except OSError as exc:
        raise SystemExit(
            f"could not read requirements file {requirements}: {exc}"
        ) from None

    pattern = re.compile(rf"^\s*{re.escape(package)}\s*==\s*([^\s;#]*)")
    for line in lines:
        match = pattern.match(line)
        if match is None:
            continue
        version = match.group(1)
        if version:
            return version
        raise SystemExit(
            f"requirements file {requirements} has an empty {package} version; "
            f"expected {package}==<version>"
        )

    raise SystemExit(
        f"requirements file {requirements} has no {package} pin; "
        f"expected {package}==<version>"
    )


def installed_version(venv_python: Path, package: str) -> str | None:
    if not venv_python.is_file():
        return None
    result = run(
        [
            str(venv_python),
            "-c",
            (
                "from importlib.metadata import PackageNotFoundError, version; "
                f"\ntry:\n print(version({package!r}))\n"
                "except PackageNotFoundError:\n pass"
            ),
        ],
        capture=True,
    )
    return result.stdout.strip() or None


def command_install_python_tools(_: argparse.Namespace) -> None:
    venv_dir = ROOT / ".venv"
    venv_bin = venv_dir / ("Scripts" if is_windows() else "bin")
    venv_python = venv_bin / ("python.exe" if is_windows() else "python")
    pins = [
        (package, pinned_version(requirements, package))
        for package, requirements in PYTHON_TOOL_PINS
    ]
    if all(
        installed_version(venv_python, package) == version for package, version in pins
    ):
        tools = ", ".join(f"{package} {version}" for package, version in pins)
        print(f"Python tools already installed: {tools}.")
        return

    if not venv_python.is_file():
        run([sys.executable, "-m", "venv", str(venv_dir)])
    run(
        [
            str(venv_python),
            "-m",
            "pip",
            "install",
            "-r",
            str(ROOT / "requirements.txt"),
        ]
    )


@contextmanager
def frontend_install_lock() -> Iterator[int]:
    """Serialize stamp checks and npm ci across processes in this checkout.

    On POSIX, closing this descriptor releases the lock only after the last
    inheriting descendant closes it too; never explicitly unlock it.
    On Windows, killing only the helper can leave npm running unlocked; end the
    orphaned npm/node process before the next run, which reinstalls on its own.
    """
    lock_path = ROOT / ".tmp" / "frontend-install.lock"
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    with lock_path.open("a+b") as lock:
        if is_windows():
            import msvcrt

            # Windows locks a byte range starting at the current position.
            if lock.tell() == 0:
                lock.write(b"\0")
                lock.flush()
            lock.seek(0)
            try:
                msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
            except OSError as exc:
                if exc.errno != errno.EACCES:
                    raise
                print("Waiting for another frontend install to finish ...", flush=True)
                while True:
                    try:
                        msvcrt.locking(lock.fileno(), msvcrt.LK_LOCK, 1)
                        break
                    except OSError as exc:
                        if exc.errno != errno.EDEADLOCK:
                            raise
                        # LK_LOCK gives up after its own retries; keep waiting.
                        continue
            try:
                yield lock.fileno()
            finally:
                lock.seek(0)
                msvcrt.locking(lock.fileno(), msvcrt.LK_UNLCK, 1)
        else:
            import fcntl

            try:
                fcntl.flock(lock.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                print("Waiting for another frontend install to finish ...", flush=True)
                fcntl.flock(lock.fileno(), fcntl.LOCK_EX)
            yield lock.fileno()


def command_frontend_ci_install(args: argparse.Namespace) -> None:
    with frontend_install_lock() as lock_fd:
        web_dir = ROOT / "web"
        # The stamp lives inside node_modules, so removing node_modules removes it.
        stamp = web_dir / "node_modules" / FRONTEND_INSTALL_STAMP
        hidden_lockfile = stamp.parent / ".package-lock.json"
        # Everything the installed tree depends on: a package.json edit without a
        # lockfile update must reach `npm ci`, which rejects the mismatch, and a
        # Node.js or platform change invalidates the native modules.
        current = "\n".join(
            [
                *(
                    sha256_file(web_dir / name)
                    for name in ("package.json", "package-lock.json")
                ),
                ci_version("CI_NODE"),
                f"{sys.platform} {platform.machine()}",
            ]
        )
        if hidden_lockfile.is_file():
            installed = f"{current}\n{sha256_file(hidden_lockfile)}"
            if stamp.is_file() and stamp.read_text(encoding="utf-8") == installed:
                print(
                    "Frontend dependencies already installed "
                    "from the committed lockfile."
                )
                return

        # Only the project-local runtime's npm; `which` finds npm.cmd on Windows.
        node_bin_dir = node_executable(Path(args.node_dir)).parent
        npm = shutil.which("npm", path=str(node_bin_dir))
        if npm is None:
            raise SystemExit(
                f"missing executable: npm in {node_bin_dir}; run just ensure-node"
            )
        stamp.unlink(missing_ok=True)
        run([npm, "ci"], cwd=web_dir, pass_fds=() if is_windows() else (lock_fd,))
        if not hidden_lockfile.is_file():
            raise SystemExit(
                f"npm ci did not write the installed tree: {hidden_lockfile}"
            )
        installed = f"{current}\n{sha256_file(hidden_lockfile)}"
        stamp.write_text(installed, encoding="utf-8")


# The scan takes under a minute alone, but the full check runs it beside every
# test suite. The limit only stops a hung scan.
SEMGREP_SCAN_SECONDS = 900
SEMGREP_TEST_SECONDS = 180


def command_semgrep_test(args: argparse.Namespace) -> None:
    run([args.semgrep, *args.semgrep_args], timeout=SEMGREP_TEST_SECONDS)


def command_semgrep_packages(args: argparse.Namespace) -> None:
    scan_packages(Path(args.semgrep).resolve(), ROOT / "internal")


def scan_packages(semgrep: Path, source: Path) -> None:
    with tempfile.TemporaryDirectory(prefix="officer-packages-") as directory:
        work = Path(directory)
        run(
            [
                "go",
                "run",
                "./checks/internal/packageview",
                str(source),
                str(work / "internal"),
            ],
            timeout=120,
        )
        files = {path.relative_to(work) for path in work.rglob("package.go")}
        if not files:
            raise SystemExit("semgrep-packages: no packages")
        report = work / "scan.json"
        run(
            [
                str(semgrep),
                "--config",
                str(ROOT / "checks/semgrep/no-private-key-formatting.yml"),
                "--error",
                "--timeout",
                "0",
                "--metrics=off",
                "--disable-version-check",
                "--max-target-bytes",
                "0",
                "--no-git-ignore",
                f"--json-output={report}",
                ".",
            ],
            cwd=work,
            timeout=120,
        )
        data = json.loads(report.read_text(encoding="utf-8"))
        missing = files - {Path(path) for path in data["paths"]["scanned"]}
        if data["errors"] or missing:
            raise SystemExit(
                f"semgrep-packages: errors={data['errors']} missing={missing}"
            )


def command_semgrep_scan(args: argparse.Namespace) -> None:
    with tempfile.TemporaryDirectory(prefix="officer-semgrep-") as temporary_dir:
        report_path = Path(temporary_dir) / "scan.json"
        run(
            [args.semgrep, *args.semgrep_args, f"--json-output={report_path}"],
            timeout=SEMGREP_SCAN_SECONDS,
        )
        try:
            report = json.loads(report_path.read_text(encoding="utf-8"))
            errors = report["errors"]
            if not isinstance(errors, list):
                raise ValueError("errors must be a list")
            for error in errors:
                error_type = error["type"]
                if isinstance(error_type, list):
                    error_type = error_type[0]
                if not isinstance(error_type, str):
                    raise ValueError("error type must be a string or a named list")
                print(
                    f"semgrep-scan: error: {error_type} "
                    f"rule={error.get('rule_id')} path={error.get('path')} "
                    f"{error.get('message', '')}",
                    file=sys.stderr,
                )
        except (
            OSError,
            UnicodeError,
            ValueError,
            KeyError,
            TypeError,
            IndexError,
        ) as exc:
            raise SystemExit(
                f"semgrep-scan: missing, unreadable or malformed JSON report: {exc}"
            ) from None
        if errors:
            raise SystemExit(1)


def command_check_gofmt(args: argparse.Namespace) -> None:
    result = run(["gofmt", "-l", *args.paths], capture=True)
    unformatted = result.stdout.strip()
    if unformatted:
        print(unformatted)
        raise SystemExit(1)


def command_check_public_packages(_: argparse.Namespace) -> None:
    allowlist = ROOT / "checks" / "public-packages.txt"
    try:
        listed = set(allowlist.read_text(encoding="utf-8").splitlines())
    except OSError as exc:
        raise SystemExit(
            f"could not read public package allowlist {allowlist}: {exc}"
        ) from None

    result = run(
        ["go", "list", "-find", "-f", "{{.ImportPath}}", "./..."],
        capture=True,
        env=go_env(),
    )
    public: set[str] = set()
    for import_path in result.stdout.splitlines():
        if "internal" not in import_path.split("/"):
            public.add(import_path)

    unlisted = sorted(public - listed)
    missing = sorted(listed - public)
    for import_path in unlisted:
        print(f"public package not listed in {allowlist}: {import_path}")
    for import_path in missing:
        print(f"listed in {allowlist} but not a public package: {import_path}")
    if unlisted or missing:
        raise SystemExit(1)


def windows_cgo_compiler_command(compiler: Sequence[str]) -> str:
    compiler_key = tuple(compiler)
    cached = _WINDOWS_CGO_COMPILER_COMMANDS.get(compiler_key)
    if cached is not None:
        return cached
    wrapper_dir = Path(tempfile.mkdtemp(prefix="pit-officer-go-cgo-"))
    _WINDOWS_CGO_WRAPPER_DIRS.add(wrapper_dir)
    wrapper = wrapper_dir / "cc_wrapper.py"
    wrapper.write_text(
        "\n".join(
            [
                "from __future__ import annotations",
                "",
                "import subprocess",
                "import sys",
                "",
                'filtered = {"-mthreads", "-s"}',
                "args = [arg for arg in sys.argv[1:] if arg not in filtered]",
                "raise SystemExit(subprocess.call(args))",
                "",
            ]
        ),
        encoding="utf-8",
    )
    command = subprocess.list2cmdline([sys.executable, str(wrapper), *compiler])
    _WINDOWS_CGO_COMPILER_COMMANDS[compiler_key] = command
    return command


def go_env() -> dict[str, str]:
    env = os.environ.copy()
    env["CGO_ENABLED"] = "1"
    if is_windows():
        if "CC" not in env:
            if not shutil.which("clang"):
                raise SystemExit("missing cgo C compiler: install LLVM clang or set CC")
            env["CC"] = os.environ.get(
                "PIT_WINDOWS_CGO_CC"
            ) or windows_cgo_compiler_command(["clang", "-fuse-ld=lld"])
        if "CXX" not in env:
            if not shutil.which("clang++"):
                raise SystemExit(
                    "missing cgo C++ compiler: install LLVM clang++ or set CXX"
                )
            env["CXX"] = os.environ.get(
                "PIT_WINDOWS_CGO_CXX"
            ) or windows_cgo_compiler_command(["clang++", "-fuse-ld=lld"])
    return env


def command_check_cgo_toolchain(_: argparse.Namespace) -> None:
    if os.environ.get("CGO_ENABLED") == "0":
        raise SystemExit("CGO_ENABLED=0 is not supported: OpenPit requires cgo")
    env = go_env()
    compiler = env.get("CC") or ("clang" if is_windows() else "cc")
    executable = compiler.split()[0]
    if not shutil.which(executable) and not Path(executable).is_file():
        raise SystemExit(f"missing cgo C compiler: {executable}")


def command_go(args: argparse.Namespace) -> None:
    run(["go", *args.go_args], env=go_env())


def command_go_tool(args: argparse.Namespace) -> None:
    run(args.tool_args, env=go_env())


def command_dylib_dev(args: argparse.Namespace) -> None:
    mode = build_mode(args.mode)
    pit_dir = resolve_checkout(args.pit_checkout)
    command = ["cargo", "build", "-p", "openpit-ffi", "--locked"]
    if mode == "release":
        command.append("--release")
    command.extend(["--manifest-path", str(pit_dir / "Cargo.toml")])
    run(command, cwd=pit_dir)


def dev_go_env(
    pit_checkout: str,
    workspace_file: Path,
    mode: str = "release",
) -> dict[str, str]:
    env = os.environ.copy()
    env.update(go_env())
    env["GOWORK"] = str(workspace_file)
    env["OPENPIT_RUNTIME_LIBRARY_PATH"] = str(local_runtime_library(pit_checkout, mode))
    return env


def write_dev_workspace(pit_checkout: str, workspace_dir: Path) -> Path:
    pit_dir = resolve_checkout(pit_checkout)
    run(
        [
            "go",
            "work",
            "init",
            str(ROOT),
            str(pit_dir / "bindings" / "go"),
        ],
        cwd=workspace_dir,
    )
    return workspace_dir / "go.work"


def command_go_dev(args: argparse.Namespace) -> None:
    mode = build_mode(args.mode)
    with tempfile.TemporaryDirectory(prefix="pit-officer-go-work-") as temp_dir:
        work_dir = Path(temp_dir)
        workspace_file = write_dev_workspace(args.pit_checkout, work_dir)
        run(
            ["go", *args.go_args],
            env=dev_go_env(args.pit_checkout, workspace_file, mode),
        )


def command_go_tool_dev(args: argparse.Namespace) -> None:
    mode = build_mode(args.mode)
    with tempfile.TemporaryDirectory(prefix="pit-officer-go-work-") as temp_dir:
        work_dir = Path(temp_dir)
        workspace_file = write_dev_workspace(args.pit_checkout, work_dir)
        run(
            args.tool_args,
            env=dev_go_env(args.pit_checkout, workspace_file, mode),
        )


def reset_serve_database(init_config: str, sqlite_path: str | None = None) -> None:
    """Move a stopped dev database aside before initialization.

    With sqlite_path, the database is the file before its query parameters.
    Otherwise it is this checkout's per-commit file next to the
    path from PIT_OFFICER_SQLITE_PATH (default pit-officer.db). A relative path
    is relative to the checkout.
    """
    if not Path(init_config).is_file():
        raise SystemExit(f"initialization file not found: {init_config}")
    if sqlite_path is None:
        configured = os.environ.get("PIT_OFFICER_SQLITE_PATH", "")
        path = Path(configured if configured else "pit-officer.db")
    else:
        # Mirror sqlite.DatabaseFilePath, including its non-file refusals.
        name = sqlite_path.partition("?")[0]
        if name == "" or name == ":memory:" or name.startswith("file:"):
            raise SystemExit(f"database path {sqlite_path!r} is not a file path")
        path = Path(name)
    if not path.is_absolute():
        path = ROOT / path
    # The per-commit file is opened only by a non-release build; an explicit path
    # may be open in a release build too, which names its state file differently.
    state_names = ["officer-runtime.non-release.json"]
    if sqlite_path is not None:
        state_names.append("officer-runtime.json")
    for state_name in state_names:
        state = path.parent / state_name
        if state.exists():
            raise SystemExit(
                "stop Officer before resetting its database; "
                f"runtime state exists: {state}"
            )
    if sqlite_path is None:
        commit = run(["git", "rev-parse", "HEAD"], capture=True).stdout.strip()
        if not re.fullmatch(r"[0-9a-f]{40}", commit):
            raise SystemExit(f"invalid build commit: {commit!r}")
        database = Path(f"{path}.non-release-{commit}")
    else:
        database = path
    if database.is_symlink() or (database.exists() and not database.is_file()):
        raise SystemExit(f"database is not a regular file: {database}")
    suffixes = ("", "-wal", "-shm", "-journal")
    sources = [Path(f"{database}{suffix}") for suffix in suffixes]
    if not database.exists():
        if any(source.exists() or source.is_symlink() for source in sources[1:]):
            raise SystemExit(
                f"SQLite sidecar files exist without their database: {database}"
            )
        return
    stamp = datetime.now().astimezone().strftime("%Y%m%dT%H%M%S.%f%z")
    backup = Path(f"{database}.backup-{stamp}")
    moves = []
    for source, suffix in zip(sources, suffixes, strict=True):
        if source.is_symlink() or (source.exists() and not source.is_file()):
            raise SystemExit(f"SQLite file is not a regular file: {source}")
        destination = Path(f"{backup}{suffix}")
        if destination.exists() or destination.is_symlink():
            raise SystemExit(f"backup destination already exists: {destination}")
        if source.exists():
            moves.append((source, destination))
    for source, destination in moves:
        source.rename(destination)
        print(f"moved {source} to {destination}", flush=True)


def officer_launch_args(args: argparse.Namespace) -> list[str]:
    if args.reset_init is None:
        return args.officer_args
    serve = args.officer_args
    if serve == ["serve"]:
        sqlite_path = None
    elif len(serve) == 3 and serve[:2] == ["serve", "-sqlite-path"] and serve[2]:
        sqlite_path = serve[2]
    else:
        raise SystemExit(
            f"--reset-init accepts only: serve [-sqlite-path PATH]; got {serve}"
        )
    reset_serve_database(args.reset_init, sqlite_path)
    return [*serve, "-init", args.reset_init]


def officer_launch_env(args: argparse.Namespace) -> dict[str, str]:
    env = os.environ.copy()
    if args.officer_args[:1] == ["serve"] and not env.get("PIT_OFFICER_HTTP_ADDR"):
        env["PIT_OFFICER_HTTP_ADDR"] = "127.0.0.1:61207"
    return env


def command_run_officer(args: argparse.Namespace) -> None:
    executable = ROOT / officer_binary()
    if not executable.is_file():
        raise SystemExit(f"{executable} not found; run the build recipe first")
    run([str(executable), *officer_launch_args(args)], env=officer_launch_env(args))


def command_run_officer_dev(args: argparse.Namespace) -> None:
    mode = build_mode(args.mode)
    executable = ROOT / officer_binary()
    if not executable.is_file():
        raise SystemExit(f"{executable} not found; run the build recipe first")
    env = officer_launch_env(args)
    env["OPENPIT_RUNTIME_LIBRARY_PATH"] = str(
        local_runtime_library(args.pit_checkout, mode)
    )
    run([str(executable), *officer_launch_args(args)], env=env)


def docker_container_state(container: str) -> dict[str, Any]:
    inspected = run(
        ["docker", "inspect", "--format", "{{json .State}}", container], capture=True
    )
    return json.loads(inspected.stdout)


def fail_with_container_logs(container: str, message: str) -> NoReturn:
    run(["docker", "logs", container])
    raise SystemExit(message)


def wait_until_container_healthy(container: str) -> None:
    deadline = time.monotonic() + DOCKER_START_TIMEOUT_SECONDS
    while True:
        state = docker_container_state(container)
        if "Health" not in state:
            raise SystemExit("the image defines no HEALTHCHECK to wait for")
        health = state["Health"]["Status"]
        if not state["Running"]:
            fail_with_container_logs(
                container,
                f"the container exited with code {state['ExitCode']} "
                f"before it became healthy",
            )
        if health == "healthy":
            return
        if health == "unhealthy":
            probe = state["Health"]["Log"][-1]["Output"].strip()
            fail_with_container_logs(
                container, f"the container is unhealthy; last probe: {probe}"
            )
        if time.monotonic() >= deadline:
            fail_with_container_logs(
                container,
                f"the container was not healthy within "
                f"{DOCKER_START_TIMEOUT_SECONDS}s (health: {health})",
            )
        time.sleep(2)


def command_docker_start_check(args: argparse.Namespace) -> None:
    # Created and started apart, so a container that fails to start is still
    # removed.
    created = run(
        [
            "docker",
            "create",
            "--pull=never",
            f"--platform={args.platform}",
            "--publish",
            f"127.0.0.1::{SERVE_CONTAINER_PORT}",
            args.image,
        ],
        capture=True,
    )
    container = created.stdout.strip()
    try:
        run(["docker", "start", container], capture=True)
        wait_until_container_healthy(container)
        addresses = run(
            ["docker", "port", container, SERVE_CONTAINER_PORT], capture=True
        ).stdout.split()
        if len(addresses) != 1:
            raise SystemExit(
                f"expected one host address for {SERVE_CONTAINER_PORT}, got {addresses}"
            )
        url = f"http://{addresses[0]}/healthz"
        try:
            with urllib.request.urlopen(url, timeout=10) as response:
                status = response.status
        except urllib.error.HTTPError as exc:
            status = exc.code
        except (OSError, http.client.HTTPException) as exc:
            fail_with_container_logs(container, f"{url} did not answer: {exc}")
        if status != 200:
            fail_with_container_logs(
                container, f"{url} answered {status}, expected 200"
            )
        print(f"{args.image} ({args.platform}) is healthy; {url} answered 200")
    finally:
        run(["docker", "rm", "--force", "--volumes", container], capture=True)


def command_vendor_swagger_ui(_: argparse.Namespace) -> None:
    url = (
        "https://registry.npmjs.org/swagger-ui-dist/-/"
        f"swagger-ui-dist-{SWAGGER_UI_VERSION}.tgz"
    )
    try:
        with urllib.request.urlopen(url, timeout=60) as response:
            tarball = response.read()
    except (OSError, http.client.HTTPException) as exc:
        raise SystemExit(f"could not download {url}: {exc}") from None
    digest = base64.b64encode(hashlib.sha512(tarball).digest()).decode("ascii")
    if f"sha512-{digest}" != SWAGGER_UI_INTEGRITY:
        raise SystemExit(
            f"{url} has integrity sha512-{digest}, "
            f"not the pinned {SWAGGER_UI_INTEGRITY}"
        )

    # Read every file before writing any, so a tarball that lacks one leaves
    # the vendored copy untouched.
    contents: dict[str, bytes] = {}
    with tarfile.open(fileobj=io.BytesIO(tarball), mode="r:gz") as archive:
        for name in (
            "LICENSE",
            "NOTICE",
            "swagger-ui-bundle.js",
            "swagger-ui-bundle.js.LICENSE.txt",
            "swagger-ui.css",
        ):
            try:
                member = archive.getmember(f"package/{name}")
            except KeyError:
                raise SystemExit(f"{url} has no package/{name}") from None
            extracted = archive.extractfile(member) if member.isfile() else None
            if extracted is None:
                raise SystemExit(f"package/{name} in {url} is not a regular file")
            contents[name] = extracted.read()

    target = ROOT / "httpapi" / "swaggerui"
    target.mkdir(exist_ok=True)
    for name, content in contents.items():
        (target / name).write_bytes(content)
    sums = "".join(
        f"{hashlib.sha256(contents[name]).hexdigest()}  {name}\n"
        for name in sorted(contents)
    )
    (target / "SHA256SUMS").write_bytes(sums.encode("ascii"))
    print(f"swagger-ui-dist {SWAGGER_UI_VERSION} vendored into {target}")


def release_version(value: str) -> str:
    if not RELEASE_VERSION.fullmatch(value):
        raise SystemExit(
            f"release version {value!r} is neither X.Y.Z nor X.Y.Z-rc.N (no v prefix)"
        )
    return value


def git_succeeds(*args: str) -> bool:
    return subprocess.run(["git", *args], cwd=ROOT).returncode == 0


def check_release_notes_content(version: str, notes: Path) -> None:
    if not notes.is_file():
        raise SystemExit(f"release notes file {notes} is required")
    lines = notes.read_text(encoding="utf-8").splitlines()
    marker = f"<!-- release-version: {version} -->"
    if not lines or lines[0] != marker:
        raise SystemExit(f"{notes} must start with {marker}")
    if not any(line.strip() for line in lines[1:]):
        raise SystemExit(f"{notes} must contain release notes after {marker}")


def check_committed_release_notes(version: str) -> None:
    if not git_succeeds("cat-file", "-e", f"HEAD:{RELEASE_NOTES}"):
        raise SystemExit(f"{RELEASE_NOTES} is not committed at HEAD")
    if not git_succeeds("diff", "--quiet", "HEAD", "--", RELEASE_NOTES):
        raise SystemExit(f"{RELEASE_NOTES} differs from its committed version")
    check_release_notes_content(version, ROOT / RELEASE_NOTES)


def command_check_release_notes(args: argparse.Namespace) -> None:
    version = release_version(args.version)
    check_committed_release_notes(version)
    check_release_version(version)


def check_release_version(version: str) -> None:
    server = json.loads((ROOT / "server.json").read_text(encoding="utf-8"))
    if server["version"] != version:
        raise SystemExit(
            f"server.json version {server['version']!r} differs from release {version}"
        )
    if "packages" in server:
        for index, package in enumerate(server["packages"]):
            if package["version"] != version:
                raise SystemExit(
                    f"server.json packages[{index}].version {package['version']!r} "
                    f"differs from release {version}"
                )


def command_check_release_version(args: argparse.Namespace) -> None:
    check_release_version(release_version(args.version))


def next_release_version(kind: str) -> str:
    tags = run(
        ["git", "tag", "--merged", "HEAD", "--list", "v*"], capture=True
    ).stdout.split()
    released = [
        tuple(int(part) for part in match.groups())
        for match in map(STABLE_RELEASE_TAG.fullmatch, tags)
        if match
    ]
    # Before the first release the version is 0.0.0, so the first minor
    # release is 0.1.0.
    major, minor, patch = max(released, default=(0, 0, 0))
    if kind == "major":
        return f"{major + 1}.0.0"
    if kind == "minor":
        return f"{major}.{minor + 1}.0"
    return f"{major}.{minor}.{patch + 1}"


def command_release_version(args: argparse.Namespace) -> None:
    print(next_release_version(args.kind))


def check_release_checkout() -> None:
    branch = run(["git", "branch", "--show-current"], capture=True).stdout.strip()
    if branch != "release":
        raise SystemExit(
            f"a release is cut on release, not on {branch or 'a detached HEAD'}"
        )
    if run(
        ["git", "status", "--porcelain", "--untracked-files=all"], capture=True
    ).stdout:
        raise SystemExit("the working tree has local changes; commit them first")


def command_release(args: argparse.Namespace) -> None:
    check_release_checkout()
    version = next_release_version(args.kind)
    notes = Path(args.notes_file)
    # Notes kept inside the checkout would be untracked work in the tree the
    # release commit is cut from.
    if not notes.is_absolute() or notes.resolve().is_relative_to(ROOT):
        raise SystemExit(
            f"release notes file {notes} must be an absolute path outside {ROOT}"
        )
    check_release_notes_content(version, notes)
    tag = f"v{version}"
    if git_succeeds("rev-parse", "--quiet", "--verify", f"refs/tags/{tag}"):
        raise SystemExit(f"tag {tag} already exists")

    run(["just", "check"])
    check_release_checkout()
    shutil.copyfile(notes, ROOT / RELEASE_NOTES)
    server_path = ROOT / "server.json"
    server = json.loads(server_path.read_text(encoding="utf-8"))
    server["version"] = version
    if "packages" in server:
        for package in server["packages"]:
            package["version"] = version
    server_path.write_text(
        json.dumps(server, indent=2, ensure_ascii=False) + "\n", encoding="utf-8"
    )
    check_release_version(version)
    run(["git", "add", "--", RELEASE_NOTES, "server.json"])
    run(["git", "commit", "--message", f"Release {version}"])
    run(
        [
            "git",
            "tag",
            "--annotate",
            tag,
            "refs/heads/release",
            "--message",
            f"Release {version}",
        ]
    )
    check_committed_release_notes(version)
    print(f"tagged {tag}; publish with: git push --atomic origin release {tag}")


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser()
    subparsers = parser.add_subparsers(dest="command", required=True)

    subparsers.add_parser("export-ci-env").set_defaults(func=command_export_ci_env)

    subparser = subparsers.add_parser("ensure-node")
    subparser.add_argument("node_dir")
    subparser.set_defaults(func=command_ensure_node)

    subparsers.add_parser("install-python-tools").set_defaults(
        func=command_install_python_tools
    )

    subparser = subparsers.add_parser("frontend-ci-install")
    subparser.add_argument("node_dir")
    subparser.set_defaults(func=command_frontend_ci_install)

    for name, handler in (
        ("semgrep-scan", command_semgrep_scan),
        ("semgrep-packages", command_semgrep_packages),
        ("semgrep-test", command_semgrep_test),
    ):
        subparser = subparsers.add_parser(name)
        subparser.add_argument("semgrep")
        subparser.add_argument("semgrep_args", nargs=argparse.REMAINDER)
        subparser.set_defaults(func=handler)

    subparser = subparsers.add_parser("check-gofmt")
    subparser.add_argument("paths", nargs="+")
    subparser.set_defaults(func=command_check_gofmt)

    subparsers.add_parser("check-public-packages").set_defaults(
        func=command_check_public_packages
    )

    subparsers.add_parser("check-cgo-toolchain").set_defaults(
        func=command_check_cgo_toolchain
    )

    subparser = subparsers.add_parser("go")
    subparser.add_argument("go_args", nargs=argparse.REMAINDER)
    subparser.set_defaults(func=command_go)

    subparser = subparsers.add_parser("go-tool")
    subparser.add_argument("tool_args", nargs=argparse.REMAINDER)
    subparser.set_defaults(func=command_go_tool)

    subparser = subparsers.add_parser("dylib-dev")
    subparser.add_argument("mode", choices=sorted(BUILD_MODES))
    subparser.add_argument("pit_checkout")
    subparser.set_defaults(func=command_dylib_dev)

    subparser = subparsers.add_parser("go-dev")
    subparser.add_argument("mode", choices=sorted(BUILD_MODES))
    subparser.add_argument("pit_checkout")
    subparser.add_argument("go_args", nargs=argparse.REMAINDER)
    subparser.set_defaults(func=command_go_dev)

    subparser = subparsers.add_parser("go-tool-dev")
    subparser.add_argument("mode", choices=sorted(BUILD_MODES))
    subparser.add_argument("pit_checkout")
    subparser.add_argument("tool_args", nargs=argparse.REMAINDER)
    subparser.set_defaults(func=command_go_tool_dev)

    subparser = subparsers.add_parser("run-officer")
    subparser.add_argument("--reset-init", metavar="CONFIG")
    subparser.add_argument("officer_args", nargs=argparse.REMAINDER)
    subparser.set_defaults(func=command_run_officer)

    subparser = subparsers.add_parser("run-officer-dev")
    subparser.add_argument("mode", choices=sorted(BUILD_MODES))
    subparser.add_argument("pit_checkout")
    subparser.add_argument("--reset-init", metavar="CONFIG")
    subparser.add_argument("officer_args", nargs=argparse.REMAINDER)
    subparser.set_defaults(func=command_run_officer_dev)

    subparser = subparsers.add_parser("docker-start-check")
    subparser.add_argument("image")
    subparser.add_argument("platform")
    subparser.set_defaults(func=command_docker_start_check)

    subparsers.add_parser("vendor-swagger-ui").set_defaults(
        func=command_vendor_swagger_ui
    )

    subparser = subparsers.add_parser("check-release-notes")
    subparser.add_argument("version")
    subparser.set_defaults(func=command_check_release_notes)

    subparser = subparsers.add_parser("check-release-version")
    subparser.add_argument("version")
    subparser.set_defaults(func=command_check_release_version)

    subparser = subparsers.add_parser("release-version")
    subparser.add_argument("kind", choices=RELEASE_KINDS)
    subparser.set_defaults(func=command_release_version)

    subparser = subparsers.add_parser("release")
    subparser.add_argument("kind", choices=RELEASE_KINDS)
    subparser.add_argument("notes_file")
    subparser.set_defaults(func=command_release)

    return parser


def main() -> None:
    args = clean_cli_args(build_parser().parse_args())
    try:
        args.func(args)
    except subprocess.CalledProcessError as exc:
        if exc.stdout:
            print(exc.stdout, end="", file=sys.stdout)
        if exc.stderr:
            print(exc.stderr, end="", file=sys.stderr)
        raise SystemExit(exc.returncode) from None


if __name__ == "__main__":
    main()
