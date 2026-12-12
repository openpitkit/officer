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

"""A release adds at most one migration per set and never edits a released one.

A database skips the migrations it has applied, so an edit to a released one
never reaches it. Until the release, the schema change is edited in place in the
one migration under development.
"""

from __future__ import annotations

import unittest
from pathlib import PurePosixPath

import just_helpers as helpers

SHARED_MIGRATIONS = "framework/store/schema/migrations/*.sql"
MIGRATION_SETS = (SHARED_MIGRATIONS, "internal/store/sqlite/app_schema*.sql")
# Rendered into the released migrations.
FRAGMENTS = "framework/store/schema/fragments/*.sql"


def statements(sql: str) -> str:
    """Return sql without its comment lines and blank lines."""
    lines = (line.rstrip() for line in sql.splitlines())
    return "\n".join(
        line for line in lines if line and not line.lstrip().startswith("--")
    )


def released_files(pattern: str) -> dict[str, tuple[str, str]]:
    """Return path -> (first release holding it, its statements) over all tags."""
    # Every tag counts, not only those merged into HEAD: a release commit stays
    # on the release branch.
    tags = helpers.run(["git", "tag", "--list", "v*"], capture=True).stdout.split()
    versions = {
        tuple(map(int, match.groups())): match[0]
        for match in map(helpers.STABLE_RELEASE_TAG.fullmatch, tags)
        if match
    }
    if not versions:
        raise AssertionError("no release tags in this clone: run git fetch --tags")
    directory = str(PurePosixPath(pattern).parent)
    released: dict[str, tuple[str, str]] = {}
    for _, tag in sorted(versions.items()):
        listing = helpers.run(
            ["git", "ls-tree", "--name-only", tag, f"{directory}/"], capture=True
        ).stdout.splitlines()
        for path in listing:
            if path not in released and PurePosixPath(path).match(pattern):
                sql = helpers.run(["git", "show", f"{tag}:{path}"], capture=True).stdout
                released[path] = (tag, statements(sql))
    return released


def current_files(pattern: str) -> dict[str, str]:
    """Return path -> statements of the files in the working tree."""
    return {
        path.relative_to(helpers.ROOT).as_posix(): statements(
            path.read_text(encoding="utf-8")
        )
        for path in helpers.ROOT.glob(pattern)
    }


def edited(released: dict[str, tuple[str, str]], current: dict[str, str]) -> list[str]:
    """Return the released files current holds differently or not at all."""
    return [
        f"{path} (released in {tag})"
        for path, (tag, sql) in released.items()
        if current.get(path) != sql
    ]


class MigrationTests(unittest.TestCase):
    def test_released_migrations_are_frozen(self) -> None:
        for pattern in (*MIGRATION_SETS, FRAGMENTS):
            with self.subTest(pattern=pattern):
                released = released_files(pattern)
                self.assertTrue(released, "no release holds a file of this set")
                self.assertEqual(
                    edited(released, current_files(pattern)),
                    [],
                    "restore the released files and put the change into the "
                    "migration under development",
                )

    def test_a_release_adds_at_most_one_migration(self) -> None:
        for pattern in MIGRATION_SETS:
            with self.subTest(pattern=pattern):
                added = sorted(current_files(pattern).keys() - released_files(pattern))
                self.assertLessEqual(
                    len(added), 1, f"merge the unreleased migrations into one: {added}"
                )

    def test_shared_versions_are_consecutive(self) -> None:
        names = [PurePosixPath(path).name for path in current_files(SHARED_MIGRATIONS)]
        versions = sorted(int(name.partition("_")[0]) for name in names)
        self.assertEqual(versions, list(range(1, len(versions) + 1)))

    def test_edited_reports_changed_statements_and_removed_files(self) -> None:
        released = {
            path: ("v0.1.0", "CREATE TABLE a (id INTEGER);")
            for path in ("same.sql", "commented.sql", "changed.sql", "removed.sql")
        }
        current = {
            "same.sql": "CREATE TABLE a (id INTEGER);\n",
            "commented.sql": "-- Note.\n\nCREATE TABLE a (id INTEGER);\n",
            "changed.sql": "CREATE TABLE a (id TEXT);\n",
            "added.sql": "CREATE TABLE b (id INTEGER);\n",
        }
        self.assertEqual(
            edited(released, {path: statements(sql) for path, sql in current.items()}),
            ["changed.sql (released in v0.1.0)", "removed.sql (released in v0.1.0)"],
        )


if __name__ == "__main__":
    unittest.main()
