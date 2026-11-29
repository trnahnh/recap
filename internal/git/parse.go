package git

import (
	"fmt"
	"strings"
)

const commitMarker = "\x01"

func splitNUL(out []byte) []string {
	fields := strings.Split(string(out), "\x00")
	if n := len(fields); n > 0 && fields[n-1] == "" {
		fields = fields[:n-1]
	}
	return fields
}

func parseNameStatus(out []byte) ([]string, error) {
	fields := splitNUL(out)
	var paths []string
	for i := 0; i < len(fields); i++ {
		status := fields[i]
		if status == "" {
			return nil, fmt.Errorf("git: empty status in diff output")
		}
		width := 1
		if status[0] == 'R' || status[0] == 'C' {
			width = 2
		}
		if i+width >= len(fields) {
			return nil, fmt.Errorf("git: truncated diff entry %q", status)
		}
		paths = append(paths, fields[i+width])
		i += width
	}
	return paths, nil
}

func parseLastTouched(out []byte) map[string]string {
	touched := map[string]string{}
	commit := ""
	for _, field := range splitNUL(out) {
		field = strings.TrimLeft(field, "\n")
		if hash, ok := strings.CutPrefix(field, commitMarker); ok {
			commit = hash
			continue
		}
		if field == "" || commit == "" {
			continue
		}
		if _, seen := touched[field]; !seen {
			touched[field] = commit
		}
	}
	return touched
}

func parsePorcelainStatus(out []byte) ([]string, error) {
	fields := splitNUL(out)
	var paths []string
	for i := 0; i < len(fields); i++ {
		entry := fields[i]
		if len(entry) < 4 || entry[2] != ' ' {
			return nil, fmt.Errorf("git: malformed status entry %q", entry)
		}
		paths = append(paths, entry[3:])
		if hasOriginalPath(entry[0]) || hasOriginalPath(entry[1]) {
			i++
		}
	}
	return paths, nil
}

func hasOriginalPath(code byte) bool {
	return code == 'R' || code == 'C'
}
