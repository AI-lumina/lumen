package main

import (
	"testing"

	"lumen/internal/share"
)

func TestPickShareByName(t *testing.T) {
	rows := []share.ShareRow{
		{ID: "s1", Name: "demo-mcp"},
		{ID: "s2", Name: "other"},
	}
	if id, ok := pickShareByName(rows, "demo-mcp"); !ok || id != "s1" {
		t.Fatalf("id=%s ok=%v", id, ok)
	}
	if _, ok := pickShareByName(rows, "missing"); ok {
		t.Fatal("missing name matched")
	}
	if _, ok := pickShareByName(nil, "x"); ok {
		t.Fatal("empty list matched")
	}
}
