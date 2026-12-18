package main

import (
	"reflect"
	"testing"
)

func TestNormalizeArgsStripsMacOSPSN(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"empty", nil, nil},
		{"only psn", []string{"-psn_0_123456"}, nil},
		{"psn with host", []string{"-psn_0_98765", "--host", "https://lumen.example.com"}, []string{"--host", "https://lumen.example.com"}},
		{"normal subcommand", []string{"ui", "--browser"}, []string{"ui", "--browser"}},
	}
	for _, c := range cases {
		got := normalizeArgs(c.in)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: normalizeArgs(%v) = %v, want %v", c.name, c.in, got, c.want)
		}
	}
}
