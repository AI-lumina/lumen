package task

import "testing"

func TestValidID(t *testing.T) {
	cases := map[string]bool{
		"T-1": true, "T-123": true, "T-999999999": true,
		"t-1": false, "T-0": false, "T-01": false, "T-1234567890": false,
		"T-": false, "T-1a": false, " T-1": false, "": false,
	}
	for id, want := range cases {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
	}
}
