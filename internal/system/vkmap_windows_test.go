//go:build windows

package system

import "testing"

// Coverage P1-2: emoji panel win+period must resolve to a VK code.
func TestVKMapPeriod(t *testing.T) {
	if resolveVK("period") != 0xBE {
		t.Fatal("period must map to VK_OEM_PERIOD")
	}
	if resolveVK("comma") == 0 || resolveVK("plus") == 0 {
		t.Fatal("comma/plus must map")
	}
}
