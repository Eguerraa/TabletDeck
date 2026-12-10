//go:build windows

package platform

import "testing"

// Go stops a program after about 2000 callbacks, and the agent lists windows and screens every
// few seconds. Making a callback per call crashed it within the hour (#3); these run well past
// that limit.
func TestEnumerationDoesNotRunOutOfCallbacks(t *testing.T) {
	p := New().(*win)
	for i := 0; i < 2500; i++ {
		p.topWindows(true)
		if _, err := p.Displays(nil); err != nil {
			t.Fatal(err)
		}
		p.FrontApp()
		childProcessExe(0, 0)
	}
}
