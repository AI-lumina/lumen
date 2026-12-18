package main

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestAppBrowserCandidatesFor(t *testing.T) {
	emptyEnv := func(string) string { return "" }

	t.Run("darwin includes system and user Applications browsers", func(t *testing.T) {
		got := appBrowserCandidatesFor("darwin", "/Users/alice", emptyEnv)
		want := []string{
			filepath.Join("/Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome"),
			filepath.Join("/Applications", "Microsoft Edge.app", "Contents", "MacOS", "Microsoft Edge"),
			filepath.Join("/Applications", "Brave Browser.app", "Contents", "MacOS", "Brave Browser"),
			filepath.Join("/Users/alice", "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome"),
			filepath.Join("/Users/alice", "Applications", "Microsoft Edge.app", "Contents", "MacOS", "Microsoft Edge"),
			filepath.Join("/Users/alice", "Applications", "Brave Browser.app", "Contents", "MacOS", "Brave Browser"),
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("darwin candidates = %v, want %v", got, want)
		}
	})

	t.Run("LUMEN_UI_BROWSER default disables app mode candidates", func(t *testing.T) {
		got := appBrowserCandidatesFor("darwin", "/Users/alice", func(k string) string {
			if k == "LUMEN_UI_BROWSER" {
				return "default"
			}
			return ""
		})
		if len(got) != 0 {
			t.Fatalf("expected empty candidates for default, got %v", got)
		}
	})

	t.Run("LUMEN_UI_BROWSER explicit path wins", func(t *testing.T) {
		got := appBrowserCandidatesFor("darwin", "/Users/alice", func(k string) string {
			if k == "LUMEN_UI_BROWSER" {
				return "/opt/chrome/chrome"
			}
			return ""
		})
		want := []string{"/opt/chrome/chrome"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("explicit candidates = %v, want %v", got, want)
		}
	})
}
