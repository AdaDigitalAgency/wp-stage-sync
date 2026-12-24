package promote

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AdaDigitalAgency/wp-stage-sync/internal/config"
	"github.com/AdaDigitalAgency/wp-stage-sync/internal/progress"
)

func TestSafeJoin(t *testing.T) {
	dest := t.TempDir()

	ok := []string{"theme/twentytwenty/style.css", "plugin/woo/woo.php", "."}
	for _, name := range ok {
		if _, err := safeJoin(dest, name); err != nil {
			t.Errorf("safeJoin(%q) unexpected error: %v", name, err)
		}
	}

	bad := []string{"../escape", "../../etc/passwd", "theme/../../escape"}
	for _, name := range bad {
		if _, err := safeJoin(dest, name); err == nil {
			t.Errorf("safeJoin(%q) should have been rejected", name)
		}
	}
}

func TestUnderWPContent(t *testing.T) {
	live := "/home/example.com"
	wpContent := filepath.Join(live, "wp-content")

	if !underWPContent(live, filepath.Join(wpContent, "plugins", "woo")) {
		t.Error("a plugin path should be inside wp-content")
	}
	// The wp-content root itself must not qualify (no wholesale removal).
	if underWPContent(live, wpContent) {
		t.Error("wp-content root should not qualify")
	}
	// Paths outside wp-content must be rejected.
	if underWPContent(live, "/home/example.com-other/wp-content/x") {
		t.Error("path outside live wp-content should be rejected")
	}
	if underWPContent(live, "/etc/passwd") {
		t.Error("unrelated path should be rejected")
	}
}

func TestBackupKeepsSymlinks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	live := t.TempDir()
	plugin := filepath.Join(live, "wp-content", "plugins", "demo")
	os.MkdirAll(filepath.Join(plugin, "assets"), 0755)
	os.WriteFile(filepath.Join(plugin, "demo.php"), []byte("<?php // demo"), 0644)
	os.Symlink("demo.php", filepath.Join(plugin, "link.php"))            // link to a file
	os.Symlink("assets", filepath.Join(plugin, "assets-link"))           // link to a folder
	os.Symlink("/nonexistent/target", filepath.Join(plugin, "dangling")) // broken link

	archive, err := CreateBackup("demo.test", []SelectedItem{{Type: "plugin", Name: "demo", LivePath: plugin}}, progress.NopLogger{})
	if err != nil {
		t.Fatalf("backup with symlinks failed: %v", err)
	}
	out := t.TempDir()
	if err := extractTarGz(archive, out); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"link.php": "demo.php", "assets-link": "assets", "dangling": "/nonexistent/target"} {
		got, err := os.Readlink(filepath.Join(out, "plugin", "demo", name))
		if err != nil || got != want {
			t.Errorf("%s: link %q (%v), want %q", name, got, err, want)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(out, "plugin", "demo", "demo.php")); string(data) != "<?php // demo" {
		t.Errorf("file content = %q", data)
	}
}

// writeFile creates a file and its parent folders.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// noFlush uses an empty config folder with the live cache flush off.
func noFlush(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	s := config.LoadSettings()
	s.AutoCacheFlush = false
	if err := config.SaveSettings(s); err != nil {
		t.Fatal(err)
	}
}

// rsync writes through a live item that is a symlink, into a folder the backup
// does not hold.
func TestValidatePromoteRefusesSymlinkedLiveItem(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, "stage", "demo")
	writeFile(t, filepath.Join(stage, "demo.php"), "stage")
	writeFile(t, filepath.Join(root, "shared", "demo.php"), "live")

	for name, target := range map[string]string{
		"absolute": filepath.Join(root, "shared"),
		"relative": "shared",
		"dangling": "missing",
	} {
		live := filepath.Join(root, name)
		if err := os.Symlink(target, live); err != nil {
			t.Fatal(err)
		}
		err := ValidatePromote([]SelectedItem{{Type: AssetPlugin, Name: "demo", StagePath: stage, LivePath: live}})
		if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Errorf("%s link: err = %v, want a refusal", name, err)
		}
	}

	for _, live := range []string{filepath.Join(root, "shared"), filepath.Join(root, "not-on-live")} {
		if err := ValidatePromote([]SelectedItem{{Type: AssetPlugin, Name: "demo", StagePath: stage, LivePath: live}}); err != nil {
			t.Errorf("%s: unexpected error: %v", live, err)
		}
	}
}

// Version 0.8.0 stored only the link of a symlinked live item. Such a backup
// has no files to restore, and a relative link looked like "not on live".
func TestRestoreRefusesBackupWithOnlyALink(t *testing.T) {
	noFlush(t)
	live := t.TempDir()
	first := filepath.Join(live, "wp-content", "plugins", "first")
	demo := filepath.Join(live, "wp-content", "plugins", "demo")
	writeFile(t, filepath.Join(first, "first.php"), "old")
	writeFile(t, filepath.Join(live, "shared", "demo.php"), "live")
	if err := os.Symlink("../../shared", demo); err != nil {
		t.Fatal(err)
	}
	items := []SelectedItem{{Type: AssetPlugin, Name: "first", LivePath: first}, {Type: AssetPlugin, Name: "demo", LivePath: demo}}
	archive, err := CreateBackup("demo.test", items, progress.NopLogger{})
	if err != nil {
		t.Fatal(err)
	}
	meta, err := LoadBackupMeta(archive)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(first, "first.php"), "new")

	err = RestoreFromBackup(archive, meta, live, progress.NopLogger{})
	if err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("err = %v, want a refusal", err)
	}
	if _, err := os.Lstat(demo); err != nil {
		t.Errorf("the live link was removed: %v", err)
	}
	if got := readFile(t, filepath.Join(first, "first.php")); got != "new" {
		t.Errorf("an earlier item was restored before the refusal: %q", got)
	}
}

func TestRestoreRefusesSymlinkedLiveItem(t *testing.T) {
	noFlush(t)
	live := t.TempDir()
	demo := filepath.Join(live, "wp-content", "plugins", "demo")
	shared := filepath.Join(live, "shared")
	writeFile(t, filepath.Join(demo, "demo.php"), "old")
	writeFile(t, filepath.Join(shared, "demo.php"), "shared")
	archive, err := CreateBackup("demo.test", []SelectedItem{{Type: AssetPlugin, Name: "demo", LivePath: demo}}, progress.NopLogger{})
	if err != nil {
		t.Fatal(err)
	}
	meta, err := LoadBackupMeta(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(demo); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, demo); err != nil {
		t.Fatal(err)
	}

	err = RestoreFromBackup(archive, meta, live, progress.NopLogger{})
	if err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("err = %v, want a refusal", err)
	}
	if got := readFile(t, filepath.Join(shared, "demo.php")); got != "shared" {
		t.Errorf("restore wrote through the link: %q", got)
	}
}

type recordLogger struct {
	progress.NopLogger
	lines []string
}

func (l *recordLogger) Detail(msg string)   { l.lines = append(l.lines, msg) }
func (l *recordLogger) StepDone(msg string) { l.lines = append(l.lines, msg) }

// The TUI done screen lists only lines with "WARNING".
func TestPromoteReportsCacheFlushResult(t *testing.T) {
	const flushed, notFlushed = "Cache flushed", "WARNING: live object cache not flushed: "
	for _, c := range []struct {
		name, dropIn, exit string
		want, reject       string
	}{
		{"flushed", "", "0", flushed, notFlushed},
		{"failed", "", "1", notFlushed, flushed},
		{"skipped", "<?php // unknown drop-in", "0", notFlushed, flushed},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			bin := t.TempDir()
			if err := os.WriteFile(filepath.Join(bin, "wp"), []byte("#!/bin/sh\nexit "+c.exit+"\n"), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			live := t.TempDir()
			if err := os.MkdirAll(filepath.Join(live, "wp-content"), 0755); err != nil {
				t.Fatal(err)
			}
			if c.dropIn != "" {
				writeFile(t, filepath.Join(live, "wp-content", "object-cache.php"), c.dropIn)
			}
			log := &recordLogger{}
			if err := Execute(nil, live, "", log); err != nil {
				t.Fatal(err)
			}
			got := strings.Join(log.lines, "\n")
			if !strings.Contains(got, c.want) || strings.Contains(got, c.reject) {
				t.Errorf("log = %q, want %q and not %q", got, c.want, c.reject)
			}
		})
	}
}
