package doctor

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// hiddenName replaces field names that may be data, such as a model, a date
// or an identifier used as an object key.
const hiddenName = "<hidden name>"

// maxDepth is well above any documented response. It keeps a malformed one
// from producing an endless report.
const maxDepth = 8

var (
	plainName = regexp.MustCompile(`^[A-Za-z][A-Za-z_]{0,39}$`)
	decimal   = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
)

// shape is the structure of a JSON document: field paths and types, no values.
// Elements of an array share the path of the array followed by "[]".
type shape struct {
	documented map[string]bool // path -> required
	enums      map[string][]string

	kinds   map[string]map[string]bool // path -> types found there
	seen    map[string]int             // path -> times the field was present
	objects map[string]int             // path -> objects found there
}

func newShape(fields []string, enums map[string][]string) *shape {
	s := &shape{
		documented: map[string]bool{},
		enums:      enums,
		kinds:      map[string]map[string]bool{},
		seen:       map[string]int{},
		objects:    map[string]int{},
	}
	for _, f := range fields {
		path, optional := strings.CutSuffix(f, "?")
		s.documented[path] = !optional
	}
	return s
}

// add records the structure of a value decoded with json.Decoder.UseNumber.
func (s *shape) add(v any) { s.addAt("", v, 0) }

func (s *shape) addAt(path string, v any, depth int) {
	if s.kinds[path] == nil {
		s.kinds[path] = map[string]bool{}
	}
	kind := s.kind(path, v)
	if depth == maxDepth && (kind == "object" || kind == "array") {
		s.kinds[path][kind+" (too deep, contents ignored)"] = true
		return
	}
	s.kinds[path][kind] = true

	switch v := v.(type) {
	case map[string]any:
		s.objects[path]++
		present := map[string]bool{}
		for name, child := range v {
			childPath := s.childPath(path, name)
			present[childPath] = true
			s.addAt(childPath, child, depth+1)
		}
		for childPath := range present {
			s.seen[childPath]++
		}
	case []any:
		for _, item := range v {
			s.addAt(path+"[]", item, depth+1)
		}
	}
}

func (s *shape) childPath(parent, name string) string {
	path := join(parent, name)
	if _, ok := s.documented[path]; ok || plainName.MatchString(name) {
		return path
	}
	return join(parent, hiddenName)
}

func join(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "." + name
}

func (s *shape) kind(path string, v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			return "number"
		}
		return "integer"
	case string:
		if allowed, ok := s.enums[path]; ok {
			if slices.Contains(allowed, v) {
				return "string (a documented value)"
			}
			return "string (NOT a documented value)"
		}
		return stringKind(v)
	case []any:
		if len(v) == 0 {
			return "array (empty)"
		}
		return "array"
	default:
		return "object"
	}
}

func stringKind(s string) string {
	if s == "" {
		return "string (empty)"
	}
	if s == "true" || s == "false" {
		return "string (boolean)"
	}
	if decimal.MatchString(s) {
		return "string (decimal)"
	}
	if _, err := time.Parse(time.DateOnly, s); err == nil {
		return "string (date)"
	}
	if _, err := time.Parse(time.RFC3339, s); err == nil {
		return "string (timestamp)"
	}
	return "string"
}

// lines describes every field. With compare set it also marks the differences
// from the documented fields.
func (s *shape) lines(compare bool) []string {
	// Sort children right after their parent.
	order := strings.NewReplacer(".", "\x00", "[]", "\x01")
	paths := slices.SortedFunc(maps.Keys(s.kinds), func(a, b string) int {
		return strings.Compare(order.Replace(a), order.Replace(b))
	})

	type row struct{ path, text string }
	var rows []row
	width := 0
	for _, path := range paths {
		text := strings.Join(slices.Sorted(maps.Keys(s.kinds[path])), " | ")
		isField := path != "" && !strings.HasSuffix(path, "[]")
		if !isField && text == "object" {
			continue // its fields say it all
		}
		if isField && s.seen[path] < s.objects[parentOf(path)] {
			text += ", sometimes absent"
		}
		if _, ok := s.documented[path]; compare && isField && !ok {
			text += ", not documented"
		}
		if path == "" {
			path = "(top level)"
		}
		rows = append(rows, row{path, text})
		width = max(width, len(path))
	}

	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%-*s  %s", width, r.path, r.text))
	}
	if missing := s.missing(); compare && len(missing) > 0 {
		out = append(out, "documented but absent: "+strings.Join(missing, ", "))
	}
	return out
}

// missing lists the required fields that were never present although the
// object that should hold them was.
func (s *shape) missing() []string {
	var paths []string
	for path, required := range s.documented {
		if required && s.seen[path] == 0 && s.objects[parentOf(path)] > 0 {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return paths
}

func parentOf(path string) string {
	return path[:max(strings.LastIndex(path, "."), 0)]
}
