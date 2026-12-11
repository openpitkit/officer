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

// Command packageview assembles temporary Go inputs for the credential rules.
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// Semgrep CE resolves a field's type only when the declaration is in the
// scanned file. The second pass sees declarations before all package methods.
func main() {
	if len(os.Args) != 3 {
		log.Fatal("usage: packageview source destination")
	}
	source, destination := os.Args[1], os.Args[2]
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		return writePackage(path, filepath.Join(destination, rel))
	})
	if err != nil {
		log.Fatal(err)
	}
}

func writePackage(dir, dst string) error {
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	var imports, types, rest []ast.Decl
	var name *ast.Ident
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".go") || strings.HasSuffix(file.Name(), "_test.go") {
			continue
		}
		src, err := parser.ParseFile(fset, filepath.Join(dir, file.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if name != nil && name.Name != src.Name.Name {
			return fmt.Errorf("multiple packages in %s", dir)
		}
		name = src.Name
		for _, decl := range src.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok {
				switch gen.Tok {
				case token.IMPORT:
					imports = append(imports, decl)
					continue
				case token.TYPE:
					types = append(types, decl)
					continue
				}
			}
			rest = append(rest, decl)
		}
	}
	if name == nil {
		return nil
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "package %s\n", name.Name)
	for _, group := range [][]ast.Decl{imports, types, rest} {
		for _, decl := range group {
			if err := format.Node(&buf, fset, decl); err != nil {
				return err
			}
			buf.WriteByte('\n')
		}
	}
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dst, "package.go"), buf.Bytes(), 0o600)
}
