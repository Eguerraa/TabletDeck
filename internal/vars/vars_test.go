package vars

import "testing"

func TestRenderAndEval(t *testing.T) {
	s := New(nil)
	s.SetAll("local", map[string]any{"cpu": 93.4, "muted": true, "load": 3.42, "name": "Mac"})
	s.SetAll("checks", map[string]any{"nas.up": false, "nas.ms": 12.0})

	if got := s.Render("CPU {local.cpu}% on {local.name}"); got != "CPU 93% on Mac" {
		t.Errorf("render: %q", got)
	}
	if got := s.Render("load {local.load} {missing.x}"); got != "load 3.4 –" {
		t.Errorf("render missing: %q", got)
	}
	cases := map[string]bool{
		"local.cpu > 90": true, "local.cpu < 90": false, "local.cpu >= 93.4": true,
		"local.muted": true, "!local.muted": false, "local.muted == true": true,
		"checks.nas.up": false, "!checks.nas.up": true, "checks.nas.ms <= 12": true,
		"local.name == mac": true, "local.name != 'Mac'": false,
		"missing.var": false, "!missing.var": false, "local.cpu >": false,
	}
	for c, want := range cases {
		if got := s.Eval(c); got != want {
			t.Errorf("Eval(%q) = %v, want %v", c, got, want)
		}
	}
	for _, bad := range []string{"cpu >>> 3", "local.cpu > ", "a b", "local.cpu => 3"} {
		if ValidCondition(bad) {
			t.Errorf("ValidCondition(%q) should be false", bad)
		}
	}
	for _, good := range []string{"local.cpu > 90", "!checks.nas.up", "x == 'a b'", "local.name != Mac"} {
		if !ValidCondition(good) {
			t.Errorf("ValidCondition(%q) should be true", good)
		}
	}
	// SetAll replaces the whole prefix
	s.SetAll("checks", map[string]any{"web.up": true})
	if _, ok := s.Get("checks.nas.up"); ok {
		t.Error("old variable under prefix should be gone")
	}
}

func TestSetAllOddValues(t *testing.T) {
	s := New(nil)
	vals := map[string]any{"list": []string{"a", "b"}, "obj": map[string]int{"x": 1}, "n": 3, "ok": true}
	s.SetAll("t", vals)
	s.SetAll("t", vals) // a second call compares old and new values: this used to panic on maps and slices
	if got, _ := s.Get("t.list"); got != `["a","b"]` {
		t.Errorf("list = %v", got)
	}
	if got, _ := s.Get("t.n"); got != 3.0 {
		t.Errorf("n = %v (%T)", got, got)
	}
}
