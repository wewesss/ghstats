package collect

import (
	"path"
	"strings"
)

var excludingAttributes = []string{"linguist-documentation", "linguist-vendored", "linguist-generated"}

type attrLine struct {
	segments []string
	anchored bool
	attrs    map[string]bool
}

type attributes []attrLine

func parseAttributes(data []byte) attributes {
	var out attributes
	for _, raw := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(raw))
		if len(fields) < 2 || strings.HasPrefix(fields[0], "#") || strings.HasPrefix(fields[0], "[attr]") {
			continue
		}
		pattern := fields[0]
		if strings.HasPrefix(pattern, `"`) || strings.HasSuffix(pattern, "/") {
			continue
		}
		attrs := map[string]bool{}
		for _, f := range fields[1:] {
			name, value, hasValue := strings.Cut(f, "=")
			switch {
			case hasValue && value == "true":
				attrs[name] = true
			case hasValue && value == "false":
				attrs[name] = false
			case hasValue:
			case strings.HasPrefix(f, "-"), strings.HasPrefix(f, "!"):
				attrs[f[1:]] = false
			default:
				attrs[f] = true
			}
		}
		anchored := strings.Contains(pattern, "/")
		out = append(out, attrLine{
			segments: strings.Split(strings.TrimPrefix(pattern, "/"), "/"),
			anchored: anchored,
			attrs:    attrs,
		})
	}
	return out
}

func (a attributes) excluded(file string) bool {
	state := map[string]bool{}
	var segs []string
	for _, line := range a {
		var ok bool
		if line.anchored {
			if segs == nil {
				segs = strings.Split(file, "/")
			}
			ok = matchSegments(line.segments, segs)
		} else {
			ok = globSegment(line.segments[0], path.Base(file))
		}
		if !ok {
			continue
		}
		for name, v := range line.attrs {
			state[name] = v
		}
	}
	for _, name := range excludingAttributes {
		if state[name] {
			return true
		}
	}
	return false
}

func matchSegments(pattern, name []string) bool {
	if len(pattern) == 0 {
		return len(name) == 0
	}
	if pattern[0] == "**" {
		if len(pattern) == 1 {
			return len(name) > 0
		}
		for i := 0; i <= len(name); i++ {
			if matchSegments(pattern[1:], name[i:]) {
				return true
			}
		}
		return false
	}
	return len(name) > 0 && globSegment(pattern[0], name[0]) && matchSegments(pattern[1:], name[1:])
}

func globSegment(pattern, name string) bool {
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}
