package update

import "testing"

func TestReleased(t *testing.T) {
	cases := []struct {
		v    string
		want bool
	}{
		{"v0.2.0", true},
		{"0.2.0", true},
		{"  v0.2.0  ", true},
		{"v0.3.0-beta.1", true},
		{"v0.2.0+build.1", true},
		{"dev", false},
		{"", false},
		{"v0.2.0-", false},
		{"v0.2.0-dirty", false},
		{"v0.2.0-3-g0bcb2cc", false},
		{"v0.2.0-3-g0bcb2cc-dirty", false},
		{"v0.2.0-beta.1-3-g0bcb2cc", false},
		{"v0.2.0-beta.1-3-g0bcb2cc-dirty", false},
		{"0bcb2cc-dirty", false},
		{"v0.2", false},
		{"v0.-2.0", false},
	}
	for _, tc := range cases {
		if got := Released(tc.v); got != tc.want {
			t.Errorf("Released(%q) = %v, want %v", tc.v, got, tc.want)
		}
	}
}

func TestNormalizeVersion(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"v0.2.0", "0.2.0"},
		{"  v0.3.0-beta.1  ", "0.3.0-beta.1"},
		{"0.2.0", "0.2.0"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormalizeVersion(tc.in); got != tc.want {
			t.Errorf("NormalizeVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.2.1", "v0.2.0", true},
		{"0.3.0", "v0.2.9", true},
		{"1.0.0", "0.9.9", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.2.0", "v0.2.1", false},
		{"v0.2.0", "v0.2.0-beta.1", true},
		{"v0.2.0-beta.10", "v0.2.0-beta.2", true},
		{"v0.2.0-beta.2", "v0.2.0-beta.10", false},
		{"v0.2.0-beta.1", "v0.2.0-alpha.9", true},
		{"v0.2.0-alpha.beta", "v0.2.0-alpha.1", true},
		{"v0.2.0-alpha.1", "v0.2.0-alpha.beta", false},
		{"v0.2.0-alpha.1", "v0.2.0-alpha", true},
		{"v0.2.0-beta.1", "v0.2.0", false},
		{"v0.2.0+build.2", "v0.2.0+build.1", false},
		{"v0.2.0", "dev", false},
		{"dev", "v0.2.0", false},
	}
	for _, tc := range cases {
		if got := Newer(tc.a, tc.b); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
}
