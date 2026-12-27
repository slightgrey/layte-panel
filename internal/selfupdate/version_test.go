package selfupdate

import "testing"

func TestNewer(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"0.1.50", "0.1.49", true},
		{"0.1.100", "0.1.99", true}, // numbers, not text
		{"0.2.0", "0.1.99", true},
		{"1.0.0", "0.9.9", true},
		{"0.1.49", "0.1.49", false},
		{"0.1.48", "0.1.49", false},
		{"0.1.50", "dev", false},
		{"0.1.50", "v0.1.49-2-gabc", false},
		{"0.1.50-rc1", "0.1.49", false},
		{"", "", false},
	}
	for _, tt := range tests {
		if got := Newer(tt.a, tt.b); got != tt.want {
			t.Errorf("Newer(%q, %q) = %v", tt.a, tt.b, got)
		}
	}
	for _, bad := range []string{"v0.1.49", "0.1", "0.1.49/../x", "0.01.2", "0.1.49\n", " 0.1.49", "0.1.99999999999999999999"} {
		if IsRelease(bad) {
			t.Errorf("IsRelease(%q) = true", bad)
		}
	}
}
