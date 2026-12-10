// Package vars holds live values ("local.cpu", "checks.nas.up") that button labels and
// state rules refer to, and evaluates those labels and rules.
package vars

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Store is a concurrent map of variables with a debounced change callback.
type Store struct {
	mu       sync.RWMutex
	m        map[string]any
	onChange func()
	pending  bool
}

func New(onChange func()) *Store { return &Store{m: map[string]any{}, onChange: onChange} }

// SetAll replaces every variable under prefix ("local.", "checks.") with values.
func (s *Store) SetAll(prefix string, values map[string]any) {
	s.mu.Lock()
	changed := false
	for k := range s.m {
		if strings.HasPrefix(k, prefix+".") {
			if _, keep := values[k[len(prefix)+1:]]; !keep {
				delete(s.m, k)
				changed = true
			}
		}
	}
	for k, v := range values {
		key := prefix + "." + k
		v = scalar(v)
		if old, ok := s.m[key]; !ok || old != v {
			s.m[key] = v
			changed = true
		}
	}
	s.mu.Unlock()
	if changed {
		s.notify()
	}
}

// scalar turns a value into one that labels and rules can use and that compares safely with !=:
// strings, bools and float64 stay as they are, other numbers become float64, and anything else
// (maps, slices, structs) becomes its JSON text. Comparing two maps with != panics, which would
// stop the integration that published them.
func scalar(v any) any {
	switch x := v.(type) {
	case nil, string, bool, float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case int32:
		return float64(x)
	case uint64:
		return float64(x)
	case uint32:
		return float64(x)
	case float32:
		return float64(x)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// RemovePrefix drops every variable under prefix.
func (s *Store) RemovePrefix(prefix string) { s.SetAll(prefix, nil) }

func (s *Store) notify() {
	s.mu.Lock()
	if s.pending || s.onChange == nil {
		s.mu.Unlock()
		return
	}
	s.pending = true
	s.mu.Unlock()
	time.AfterFunc(150*time.Millisecond, func() {
		s.mu.Lock()
		s.pending = false
		s.mu.Unlock()
		s.onChange()
	})
}

func (s *Store) Get(name string) (any, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.m[name]
	return v, ok
}

// Snapshot returns all variables, sorted by name (for the admin app's picker).
func (s *Store) Snapshot() []Var {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Var, 0, len(s.m))
	for k, v := range s.m {
		out = append(out, Var{Name: k, Value: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

type Var struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

var tmplRe = regexp.MustCompile(`\{([A-Za-z0-9_.-]+)\}`)

// HasTemplate reports whether a label refers to variables.
func HasTemplate(s string) bool { return tmplRe.MatchString(s) }

// Render replaces {name} in s with the variable's value ("–" when unknown).
func (s *Store) Render(text string) string {
	return tmplRe.ReplaceAllStringFunc(text, func(m string) string {
		v, ok := s.Get(m[1 : len(m)-1])
		if !ok {
			return "–"
		}
		return Format(v)
	})
}

// Format prints numbers without noise: 34.56 -> "35", 3.4 -> "3.4", true -> "on".
func Format(v any) string {
	switch x := v.(type) {
	case float64:
		if math.Abs(x) >= 10 || x == math.Trunc(x) {
			return strconv.FormatFloat(math.Round(x), 'f', -1, 64)
		}
		return strconv.FormatFloat(x, 'f', 1, 64)
	case int:
		return strconv.Itoa(x)
	case bool:
		if x {
			return "on"
		}
		return "off"
	case nil:
		return "–"
	}
	return fmt.Sprint(v)
}

var condRe = regexp.MustCompile(`^\s*(!?)\s*([A-Za-z0-9_.-]+)\s*(?:(==|!=|>=|<=|>|<)\s*("[^"]*"|'[^']*'|[^\s<>=!"']+))?\s*$`)

// ValidCondition checks a state rule's syntax: "name", "!name" or "name OP value".
func ValidCondition(c string) bool { return condRe.MatchString(c) }

// Eval evaluates a condition. Unknown variables make it false.
func (s *Store) Eval(cond string) bool {
	res, _ := s.EvalKnown(cond)
	return res
}

// EvalKnown evaluates a condition and says whether it could: known is false when the variable
// doesn't exist (yet, or for a moment while an integration restarts) or the condition is
// malformed. Alerts use it so a missing value doesn't count as "back to normal".
func (s *Store) EvalKnown(cond string) (res, known bool) {
	m := condRe.FindStringSubmatch(cond)
	if m == nil {
		return false, false
	}
	neg, name, op, lit := m[1] == "!", m[2], m[3], strings.Trim(m[4], `"'`)
	v, ok := s.Get(name)
	if !ok {
		return false, false
	}
	if op == "" {
		return truthy(v) != neg, true
	}
	return compare(v, op, lit) != neg, true
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case string:
		return x != "" && x != "0" && !strings.EqualFold(x, "false") && !strings.EqualFold(x, "off")
	}
	return v != nil
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

func compare(v any, op, lit string) bool {
	if lit == "true" || lit == "false" {
		b, _ := strconv.ParseBool(lit)
		if op == "==" {
			return truthy(v) == b
		}
		if op == "!=" {
			return truthy(v) != b
		}
	}
	a, okA := toFloat(v)
	b, errB := strconv.ParseFloat(lit, 64)
	if okA && errB == nil {
		switch op {
		case "==":
			return a == b
		case "!=":
			return a != b
		case ">":
			return a > b
		case "<":
			return a < b
		case ">=":
			return a >= b
		case "<=":
			return a <= b
		}
	}
	sv := fmt.Sprint(v)
	switch op {
	case "==":
		return strings.EqualFold(sv, lit)
	case "!=":
		return !strings.EqualFold(sv, lit)
	}
	return false
}
