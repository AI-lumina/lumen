package client

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpdateSettingsDefaultsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)

	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if DefaultUpdateEveryMinutes != 360 {
		t.Fatalf("DefaultUpdateEveryMinutes = %d, want 360", DefaultUpdateEveryMinutes)
	}
	if !s.UpdateAutoCheck() {
		t.Fatal("default UpdateAutoCheck() = false, want true")
	}
	if !s.UpdateAutoDownload() {
		t.Fatal("default UpdateAutoDownload() = false, want true")
	}
	if got := s.UpdateEveryMinutes(); got != DefaultUpdateEveryMinutes {
		t.Fatalf("default UpdateEveryMinutes() = %d, want %d", got, DefaultUpdateEveryMinutes)
	}
	if got := s.UpdateMirror(); got != "" {
		t.Fatalf("default UpdateMirror() = %q, want empty", got)
	}
	if got := s.UpdateProxy(); got != "" {
		t.Fatalf("default UpdateProxy() = %q, want empty", got)
	}

	// nil Settings 安全回退到默认值
	var nilSettings *Settings
	if !nilSettings.UpdateAutoCheck() || !nilSettings.UpdateAutoDownload() ||
		nilSettings.UpdateEveryMinutes() != DefaultUpdateEveryMinutes ||
		nilSettings.UpdateMirror() != "" || nilSettings.UpdateProxy() != "" {
		t.Fatal("nil *Settings should return defaults safely")
	}

	autoCheck := false
	autoDownload := false
	s.Update = &UpdateSettings{
		AutoCheck:    &autoCheck,
		AutoDownload: &autoDownload,
		EveryMinutes: 60,
		Mirror:       "  https://ghfast.top/  ",
		Proxy:        "  http://127.0.0.1:7890  ",
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	reloaded, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Update == nil {
		t.Fatal("reloaded.Update = nil, want non-nil")
	}
	if reloaded.UpdateAutoCheck() {
		t.Fatal("reloaded UpdateAutoCheck() = true, want false")
	}
	if reloaded.UpdateAutoDownload() {
		t.Fatal("reloaded UpdateAutoDownload() = true, want false")
	}
	if got := reloaded.UpdateEveryMinutes(); got != 60 {
		t.Fatalf("reloaded UpdateEveryMinutes() = %d, want 60", got)
	}
	if got := reloaded.UpdateMirror(); got != "https://ghfast.top/" {
		t.Fatalf("reloaded UpdateMirror() = %q, want %q", got, "https://ghfast.top/")
	}
	if got := reloaded.UpdateProxy(); got != "http://127.0.0.1:7890" {
		t.Fatalf("reloaded UpdateProxy() = %q, want %q", got, "http://127.0.0.1:7890")
	}
}

func TestUpdateSettingsInvalidEveryFallsBack(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LUMEN_CONFIG_DIR", dir)

	raw := `{"mode":"denylist","update":{"everyMinutes":999}}`
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.UpdateEveryMinutes(); got != DefaultUpdateEveryMinutes {
		t.Fatalf("UpdateEveryMinutes() = %d, want %d", got, DefaultUpdateEveryMinutes)
	}
	if !s.UpdateAutoCheck() || !s.UpdateAutoDownload() {
		t.Fatal("unspecified autoCheck/autoDownload should default to true")
	}

	for _, valid := range []int{30, 60, 360, 1440} {
		if !ValidUpdateEvery(valid) {
			t.Fatalf("ValidUpdateEvery(%d) = false, want true", valid)
		}
	}
	for _, invalid := range []int{-1, 0, 15, 999} {
		if ValidUpdateEvery(invalid) {
			t.Fatalf("ValidUpdateEvery(%d) = true, want false", invalid)
		}
	}
}
