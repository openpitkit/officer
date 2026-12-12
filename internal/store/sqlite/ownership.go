// Copyright The Pit Project Owners. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// Please see https://officer.openpit.dev and the OWNERS file for details.

package sqlite

import (
	"errors"
	"fmt"
	"os"
)

// ErrDatabaseInUse identifies a second Officer instance on the same database.
var ErrDatabaseInUse = errors.New("database is already in use by another Officer instance")

func databaseInUse() error {
	return fmt.Errorf("%w; connect to its HTTP API or /mcp endpoint", ErrDatabaseInUse)
}

// DatabaseInUse reports whether an Officer instance owns the database file.
// A file with several hard links cannot be owned, so it is not in use.
func DatabaseInUse(path string) (bool, error) {
	file, err := openOwnershipFile(path)
	if errors.Is(err, errFileHardLinked) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("store: open database lock at %q: %w", path, err)
	}
	err = lockDatabase(file)
	if errors.Is(err, ErrDatabaseInUse) {
		return true, file.Close()
	}
	return false, errors.Join(err, file.Close())
}

// errFileHardLinked refuses a SQLite file, the database or a sidecar, that has
// more than one name.
var errFileHardLinked = errors.New("the file has multiple hard links and cannot be exclusively owned; " +
	"remove the other links or replace the file with a copy; " +
	"in a container, mount the data directory, not the file")

// databaseFileMode limits Unix file access to the owner.
const databaseFileMode os.FileMode = 0o600

// DatabaseFiles returns the database path and its possible SQLite sidecars.
func DatabaseFiles(path string) []string {
	return []string{path, path + "-wal", path + "-shm", path + "-journal"}
}
