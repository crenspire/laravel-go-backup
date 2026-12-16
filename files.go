package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// A source is a file to add to the archive.
type source struct {
	// path is the file's absolute path.
	path string
	// entry is its name in the archive: its path relative to the base path,
	// or its absolute path without the leading slash outside the base path.
	entry string
}

// collectFiles returns the files that the include paths and globs select,
// minus the excluded ones, each once, sorted by entry name. Symbolic links
// are skipped.
func collectFiles(basePath string, include, exclude []string) ([]source, error) {
	base, err := filepath.Abs(basePath)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var files []source
	add := func(abs string) {
		if seen[abs] {
			return
		}
		seen[abs] = true
		files = append(files, source{path: abs, entry: entryName(base, abs)})
	}

	for _, pattern := range include {
		pattern = filepath.ToSlash(pattern)
		absPattern := pattern
		if !path.IsAbs(pattern) {
			absPattern = path.Join(filepath.ToSlash(base), pattern)
		}
		root := filepath.FromSlash(absPattern)
		if hasMeta(pattern) {
			root = filepath.FromSlash(staticPrefix(absPattern))
		}

		info, err := os.Lstat(root)
		if errors.Is(err, fs.ErrNotExist) {
			if hasMeta(pattern) {
				continue
			}
			return nil, fmt.Errorf("backup: the path %s in BACKUP_PATHS doesn't exist", root)
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if info.Mode().IsRegular() && !isExcluded(base, root, exclude) {
				add(root)
			}
			continue
		}

		err = filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if isExcluded(base, current, exclude) {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() {
				return nil
			}
			if hasMeta(pattern) && !matchGlob(absPattern, filepath.ToSlash(current)) && !underMatch(absPattern, filepath.ToSlash(current)) {
				return nil
			}
			add(current)

			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("backup: reading %s: %w", root, err)
		}
	}
	slices.SortFunc(files, func(a, b source) int { return strings.Compare(a.entry, b.entry) })

	return files, nil
}

// underMatch reports whether file is inside a directory that pattern
// matches, so storage/* backs up everything below storage.
func underMatch(pattern, file string) bool {
	for dir := path.Dir(file); dir != "/" && dir != "."; dir = path.Dir(dir) {
		if matchGlob(pattern, dir) {
			return true
		}
	}

	return false
}

func isExcluded(base, abs string, exclude []string) bool {
	if len(exclude) == 0 {
		return false
	}
	rel := ""
	if r, err := filepath.Rel(base, abs); err == nil && r != "." && !strings.HasPrefix(r, "..") {
		rel = filepath.ToSlash(r)
	}

	return excluded(exclude, rel, filepath.ToSlash(abs))
}

// entryName returns the name of the file at abs in the archive.
func entryName(base, abs string) string {
	if rel, err := filepath.Rel(base, abs); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}

	return strings.TrimPrefix(filepath.ToSlash(filepath.Clean(abs)), "/")
}
