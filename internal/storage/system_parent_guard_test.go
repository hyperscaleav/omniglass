package storage_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The system table has no parent column (ADR-4588): which systems one is in is
// membership_relationship. Only the migrations may name the column, and this
// reads every SQL string outside them to hold that.

var (
	systemTableRef  = regexp.MustCompile(`(?i)\b(?:from|join|update|into)\s+system\b(?:\s+(?:as\s+)?([a-z_][a-z0-9_]*))?`)
	systemBareUse   = regexp.MustCompile(`(?is)\b(?:from\s+system\b(?:\s+where)?|update\s+system\s+set|insert\s+into\s+system\s*\()[^;()]*\bparent_id\b`)
	notAnAliasWords = map[string]bool{"where": true, "set": true, "on": true, "join": true, "left": true, "order": true, "group": true, "union": true, "limit": true, "for": true}
)

// namesSystemParent says whether one SQL string reads or writes a parent of a
// system.
func namesSystemParent(sql string) bool {
	if !strings.Contains(sql, "parent_id") {
		return false
	}
	if systemBareUse.MatchString(sql) {
		return true
	}
	for _, m := range systemTableRef.FindAllStringSubmatch(sql, -1) {
		alias := m[1]
		if alias == "" || notAnAliasWords[strings.ToLower(alias)] {
			alias = "system"
		}
		if regexp.MustCompile(`\b` + alias + `\.parent_id\b`).MatchString(sql) {
			return true
		}
	}
	return false
}

func TestNamesSystemParent(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]bool{
		`select id from system where parent_id = $1`:                                          true,
		`select parent_id, location_id from system`:                                           false, // caught by the schema: no such column
		`select s.parent_id from system s`:                                                    true,
		`select 1 from component c join system as o on o.id = c.id where o.parent_id is null`: true,
		`update system set parent_id = $2 where id = $1`:                                      true,
		`insert into system (name, parent_id) values ($1, $2)`:                                true,
		`select system.parent_id from system`:                                                 true,
		`select c.parent_id from component c join system s on s.id = c.id`:                    false,
		`select id from system_type where parent_id = $1`:                                     false,
		`select id from location where parent_id in (select location_id from system)`:         false,
	} {
		if got := namesSystemParent(sql); got != want {
			t.Errorf("namesSystemParent(%q) = %v, want %v", sql, got, want)
		}
	}
}

func TestNoSQLOutsideMigrationsNamesASystemParent(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	read := 0
	for _, dir := range []string{"internal", "cmd", "sim", "db"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// testdata holds guard fixtures that are never run.
				if d.Name() == "testdata" || d.Name() == "migrations" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".sql") {
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				read++
				if namesSystemParent(string(b)) {
					t.Errorf("%s names a system's parent", path)
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			read++
			ast.Inspect(f, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, err := strconv.Unquote(lit.Value); err == nil && namesSystemParent(s) {
						t.Errorf("%s names a system's parent", fset.Position(lit.Pos()))
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	if read < 100 {
		t.Fatalf("read %d files: the walk is not reaching the tree", read)
	}
}
