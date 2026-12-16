package backup

import (
	"path"
	"strings"
)

// hasMeta reports whether pattern holds a glob character.
func hasMeta(pattern string) bool {
	return strings.ContainsAny(pattern, `*?[`)
}

// checkGlob returns an error if pattern isn't a valid glob.
func checkGlob(pattern string) error {
	for _, segment := range strings.Split(pattern, "/") {
		if segment == "**" {
			continue
		}
		if _, err := path.Match(segment, ""); err != nil {
			return err
		}
	}

	return nil
}

// matchGlob reports whether name, a slash-separated path, matches pattern.
// Each segment of pattern matches one segment of name as [path.Match] does,
// and a ** segment matches any number of segments, including none.
func matchGlob(pattern, name string) bool {
	return matchSegments(strings.Split(strings.Trim(pattern, "/"), "/"), strings.Split(strings.Trim(name, "/"), "/"))
}

func matchSegments(pattern, name []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			rest := pattern[1:]
			for i := 0; i <= len(name); i++ {
				if matchSegments(rest, name[i:]) {
					return true
				}
			}

			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, _ := path.Match(pattern[0], name[0]); !ok {
			return false
		}
		pattern, name = pattern[1:], name[1:]
	}

	return len(name) == 0
}

// staticPrefix returns the directories of pattern before its first segment
// with a glob character, where a walk for its matches starts.
func staticPrefix(pattern string) string {
	segments := strings.Split(pattern, "/")
	for i, segment := range segments {
		if hasMeta(segment) {
			prefix := strings.Join(segments[:i], "/")
			if prefix == "" && strings.HasPrefix(pattern, "/") {
				return "/"
			}

			return prefix
		}
	}

	return pattern
}

// excluded reports whether the file or directory at rel (relative to the
// base path, slash-separated, or empty outside it) or abs (absolute,
// slash-separated) matches one of the exclude globs. A glob without a slash
// matches the name at any depth. The walk skips an excluded directory, so
// its contents are excluded too.
func excluded(patterns []string, rel, abs string) bool {
	for _, pattern := range patterns {
		switch {
		case !strings.Contains(strings.Trim(pattern, "/"), "/") && !strings.HasPrefix(pattern, "/"):
			if ok, _ := path.Match(pattern, path.Base(abs)); ok {
				return true
			}
		case strings.HasPrefix(pattern, "/"):
			if matchGlob(pattern, abs) {
				return true
			}
		default:
			if rel != "" && matchGlob(pattern, rel) {
				return true
			}
		}
	}

	return false
}
