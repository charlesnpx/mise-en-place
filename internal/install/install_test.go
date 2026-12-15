package install

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charlesnpx/mise-en-place/internal/config"
	"github.com/charlesnpx/mise-en-place/internal/state"
)

// withFakeHome redirects HOME so install tests don't touch the real
// ~/.local/state or ~/.claude directories.
func withFakeHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	return dir
}

func withNonInteractiveStdin(t *testing.T) {
	t.Helper()
	original := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = original
		_ = r.Close()
	})
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	restored := false
	defer func() {
		if !restored {
			os.Stdout = original
			_ = w.Close()
			_ = r.Close()
		}
	}()
	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdout = original
	restored = true
	defer r.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	restored := false
	defer func() {
		if !restored {
			os.Stderr = original
			_ = w.Close()
			_ = r.Close()
		}
	}()
	fn()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stderr = original
	restored = true
	defer r.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func writeFakeExecutable(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFakePipx(t *testing.T, dir string) string {
	t.Helper()
	script := `#!/bin/sh
set -eu
echo "pipx $@" >> "$HOME/manager.log"
echo "$@" >> "$HOME/pipx.log"
venv="$HOME/fake-pipx-venv"
if [ "$1" = "install" ]; then
  mkdir -p "$PIPX_FAKE_BIN" "$venv"
  printf '#!/bin/sh\nprintf fake-pipx-tool\\n\n' > "$venv/$PIPX_FAKE_EXE"
  chmod 755 "$venv/$PIPX_FAKE_EXE"
  ln -sf "$venv/$PIPX_FAKE_EXE" "$PIPX_FAKE_BIN/$PIPX_FAKE_EXE"
elif [ "$1" = "uninstall" ]; then
  if [ -n "${PIPX_FAKE_UNINSTALL_FAIL:-}" ]; then
    echo "simulated pipx uninstall failure" >&2
    exit 1
  fi
  target="$(readlink "$PIPX_FAKE_BIN/$PIPX_FAKE_EXE" 2>/dev/null || true)"
  if [ "$target" = "$venv/$PIPX_FAKE_EXE" ]; then
    rm -f "$PIPX_FAKE_BIN/$PIPX_FAKE_EXE"
  fi
  rm -f "$venv/$PIPX_FAKE_EXE"
fi
`
	return writeFakeExecutable(t, dir, "pipx", script)
}

func writeFakeUv(t *testing.T, dir string) string {
	t.Helper()
	script := `#!/bin/sh
set -eu
echo "uv $@" >> "$HOME/manager.log"
echo "$@" >> "$HOME/uv.log"
venv="$HOME/fake-uv-venv"
if [ "${1:-}" = "tool" ] && [ "${2:-}" = "install" ]; then
  if [ -n "${UV_FAKE_FAIL:-}" ]; then
    echo "simulated uv tool install failure" >&2
    exit 1
  fi
  mkdir -p "$UV_FAKE_BIN" "$venv"
  printf '#!/bin/sh\nprintf fake-uv-tool\\n\n' > "$venv/$UV_FAKE_EXE"
  chmod 755 "$venv/$UV_FAKE_EXE"
  ln -sf "$venv/$UV_FAKE_EXE" "$UV_FAKE_BIN/$UV_FAKE_EXE"
elif [ "${1:-}" = "tool" ] && [ "${2:-}" = "uninstall" ]; then
  target="$(readlink "$UV_FAKE_BIN/$UV_FAKE_EXE" 2>/dev/null || true)"
  if [ "$target" = "$venv/$UV_FAKE_EXE" ]; then
    rm -f "$UV_FAKE_BIN/$UV_FAKE_EXE"
  fi
  rm -f "$venv/$UV_FAKE_EXE"
fi
`
	return writeFakeExecutable(t, dir, "uv", script)
}

func withFakePipx(t *testing.T, home, executable string) string {
	t.Helper()
	bin := filepath.Join(home, "fake-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakePipx(t, bin)
	t.Setenv("PIPX_FAKE_BIN", bin)
	t.Setenv("PIPX_FAKE_EXE", executable)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bin
}

func withFakeUv(t *testing.T, home, executable string) string {
	t.Helper()
	bin := filepath.Join(home, "fake-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakeUv(t, bin)
	t.Setenv("UV_FAKE_BIN", bin)
	t.Setenv("UV_FAKE_EXE", executable)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bin
}

func withFakeManagers(t *testing.T, home, executable string) string {
	t.Helper()
	bin := filepath.Join(home, "fake-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakePipx(t, bin)
	writeFakeUv(t, bin)
	t.Setenv("PIPX_FAKE_BIN", bin)
	t.Setenv("PIPX_FAKE_EXE", executable)
	t.Setenv("UV_FAKE_BIN", bin)
	t.Setenv("UV_FAKE_EXE", executable)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return bin
}

// writeFixtureSkill creates a minimal managed skill on disk and returns the
// path to its directory.
func writeFixtureSkill(t *testing.T, root, name, claudePath, codexDirPath string) string {
	t.Helper()
	skillDir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(skillDir, "payload", "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(skillDir, "payload", "codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "payload", "claude", filepath.Base(claudePath)),
		[]byte("# claude payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "payload", "codex", "SKILL.md"),
		[]byte("# codex payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest := `name: ` + name + `
version: 0.1.0
manifest_schema: 1
min_installer: "0.0.0"
targets:
  claude:
    type: command
    payload: payload/claude/` + filepath.Base(claudePath) + `
    install_to: ` + claudePath + `
  codex:
    type: skill_dir
    payload: payload/codex/
    install_to: ` + codexDirPath + `
`
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return skillDir
}

func TestInstall_Managed_DualTarget(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	claudePath := filepath.Join(home, ".claude", "commands", "fixture.md")
	codexDir := filepath.Join(home, ".codex", "skills", "fixture/")
	writeFixtureSkill(t, skillsRoot, "fixture", claudePath, codexDir)

	reg := &config.Registry{Managed: []string{"fixture"}}
	opts := Options{
		Target:           "all",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}

	if err := One("fixture", reg, opts); err != nil {
		t.Fatalf("install: %v", err)
	}

	// Both target files exist.
	if _, err := os.Stat(claudePath); err != nil {
		t.Errorf("claude payload missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(codexDir, "SKILL.md")); err != nil {
		t.Errorf("codex payload missing: %v", err)
	}

	// state.json records the install.
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk, ok := s.Skills["fixture"]
	if !ok {
		t.Fatalf("fixture not in state.json")
	}
	if sk.Version != "0.1.0" {
		t.Errorf("version: %q", sk.Version)
	}
	if len(sk.Targets) != 2 {
		t.Errorf("targets: %d", len(sk.Targets))
	}
	if len(sk.Targets["claude"].Files) != 1 || sk.Targets["claude"].Files[0].Path != claudePath {
		t.Errorf("claude file record: %+v", sk.Targets["claude"])
	}
}

func TestPrintDelegatedNoticesUsesStdout(t *testing.T) {
	out := captureStdout(t, func() {
		printDelegatedNotices("paperclip", []string{"add Paperclip instructions to AGENTS.md", "  "})
	})
	if !strings.Contains(out, "notice: paperclip: add Paperclip instructions to AGENTS.md") {
		t.Fatalf("stdout = %q", out)
	}
}

func TestBuildPlan_DecodesColonEscapedSkillDirPaths(t *testing.T) {
	home := withFakeHome(t)
	skillDir := filepath.Join(home, "skills", "pr")
	srcDir := filepath.Join(skillDir, "codex", "pr__colon__review__colon__no-file")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("# review\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	manifest := &config.SkillManifest{
		Name: "pr",
		Targets: map[string]*config.Target{
			"codex": {
				Type:      config.TargetSkillDir,
				Payload:   "codex",
				InstallTo: filepath.Join(home, ".codex", "skills"),
			},
		},
	}
	requested := map[string]*config.Target{
		"codex": manifest.Targets["codex"],
	}

	plan, err := buildPlan(skillDir, manifest, requested)
	if err != nil {
		t.Fatalf("buildPlan: %v", err)
	}
	if len(plan) != 1 {
		t.Fatalf("expected one file op, got %d: %+v", len(plan), plan)
	}
	want := filepath.Join(home, ".codex", "skills", "pr:review:no-file", "SKILL.md")
	if plan[0].dst != want {
		t.Fatalf("dst = %q, want %q", plan[0].dst, want)
	}
}

func TestInstall_RenamedManagedSkillMigratesOldState(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	oldClaudePath := filepath.Join(home, ".claude", "commands", "review-pr.md")
	oldCodexDir := filepath.Join(home, ".codex", "skills", "review-pr/")
	newClaudePath := filepath.Join(home, ".claude", "commands", "pr-review.md")
	newCodexDir := filepath.Join(home, ".codex", "skills", "pr:review/")
	writeFixtureSkill(t, skillsRoot, "review-pr", oldClaudePath, oldCodexDir)
	writeFixtureSkill(t, skillsRoot, "pr", newClaudePath, newCodexDir)

	oldReg := &config.Registry{Managed: []string{"review-pr"}}
	opts := Options{
		Target:           "all",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}
	if err := One("review-pr", oldReg, opts); err != nil {
		t.Fatalf("install old skill: %v", err)
	}

	newReg := &config.Registry{
		Managed: []string{"pr"},
		Renames: map[string]string{"review-pr": "pr"},
	}
	if err := One("review-pr", newReg, opts); err != nil {
		t.Fatalf("install renamed skill through old name: %v", err)
	}

	if _, err := os.Stat(oldClaudePath); !os.IsNotExist(err) {
		t.Fatalf("old claude file should be removed, stat err: %v", err)
	}
	if _, err := os.Stat(filepath.Join(oldCodexDir, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("old codex file should be removed, stat err: %v", err)
	}
	if _, err := os.Stat(newClaudePath); err != nil {
		t.Fatalf("new claude file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(newCodexDir, "SKILL.md")); err != nil {
		t.Fatalf("new codex file missing: %v", err)
	}

	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Skills["review-pr"]; ok {
		t.Fatalf("old skill should not remain in state: %+v", s.Skills)
	}
	if _, ok := s.Skills["pr"]; !ok {
		t.Fatalf("new skill should be recorded in state: %+v", s.Skills)
	}
}

func TestInstallAll_SkipsExperimentalUnlessIncluded(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	stableCodexDir := filepath.Join(home, ".codex", "skills", "stable/")
	experimentalCodexDir := filepath.Join(home, ".codex", "skills", "experimental/")
	writeFixtureSkill(t, skillsRoot, "stable", filepath.Join(home, ".claude", "commands", "stable.md"), stableCodexDir)
	writeFixtureSkill(t, skillsRoot, "experimental", filepath.Join(home, ".claude", "commands", "experimental.md"), experimentalCodexDir)

	reg := &config.Registry{
		Managed:      []string{"stable", "experimental"},
		Experimental: []string{"experimental"},
	}
	opts := Options{
		Target:           "codex",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}

	out := captureStdout(t, func() {
		if err := All(reg, opts); err != nil {
			t.Fatalf("default install: %v", err)
		}
	})
	if strings.Contains(out, "experimental skill") {
		t.Fatalf("default install should not warn for skipped experimental skill: %q", out)
	}
	if _, err := os.Stat(filepath.Join(stableCodexDir, "SKILL.md")); err != nil {
		t.Fatalf("stable skill should be installed by default: %v", err)
	}
	if _, err := os.Stat(filepath.Join(experimentalCodexDir, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("experimental skill should be skipped by default, stat err: %v", err)
	}

	opts.IncludeExperimental = true
	out = captureStdout(t, func() {
		if err := All(reg, opts); err != nil {
			t.Fatalf("install --all: %v", err)
		}
	})
	if !strings.Contains(out, "warn: experimental skill experimental is included in this install") {
		t.Fatalf("expected experimental warning, got: %q", out)
	}
	if _, err := os.Stat(filepath.Join(experimentalCodexDir, "SKILL.md")); err != nil {
		t.Fatalf("experimental skill should be installed with include flag: %v", err)
	}
}

func TestInstallOne_ExperimentalWarnsAndInstalls(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	codexDir := filepath.Join(home, ".codex", "skills", "experimental/")
	writeFixtureSkill(t, skillsRoot, "experimental", filepath.Join(home, ".claude", "commands", "experimental.md"), codexDir)

	reg := &config.Registry{
		Managed:      []string{"experimental"},
		Experimental: []string{"experimental"},
	}
	opts := Options{
		Target:           "codex",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}

	out := captureStdout(t, func() {
		if err := One("experimental", reg, opts); err != nil {
			t.Fatalf("install one: %v", err)
		}
	})
	if !strings.Contains(out, "warn: experimental skill experimental is included in this install") {
		t.Fatalf("expected experimental warning, got: %q", out)
	}
	if _, err := os.Stat(filepath.Join(codexDir, "SKILL.md")); err != nil {
		t.Fatalf("experimental named install should install: %v", err)
	}
}

func TestInstall_TargetFilter(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	claudePath := filepath.Join(home, ".claude", "commands", "fixture.md")
	codexDir := filepath.Join(home, ".codex", "skills", "fixture/")
	writeFixtureSkill(t, skillsRoot, "fixture", claudePath, codexDir)

	reg := &config.Registry{Managed: []string{"fixture"}}
	opts := Options{
		Target:           "claude",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}
	if err := One("fixture", reg, opts); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Stat(claudePath); err != nil {
		t.Errorf("claude payload missing")
	}
	if _, err := os.Stat(filepath.Join(codexDir, "SKILL.md")); err == nil {
		t.Errorf("codex payload should NOT have been installed")
	}
}

func TestInstall_RefusesUnmanagedFile(t *testing.T) {
	home := withFakeHome(t)
	withNonInteractiveStdin(t)
	skillsRoot := filepath.Join(home, "skills")
	claudePath := filepath.Join(home, ".claude", "commands", "fixture.md")
	codexDir := filepath.Join(home, ".codex", "skills", "fixture/")
	writeFixtureSkill(t, skillsRoot, "fixture", claudePath, codexDir)

	// Pre-place a hand-copied file at the install destination.
	if err := os.MkdirAll(filepath.Dir(claudePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudePath, []byte("hand-copied\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &config.Registry{Managed: []string{"fixture"}}
	opts := Options{
		Target:           "claude",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}
	err := One("fixture", reg, opts)
	if err == nil {
		t.Fatalf("expected install to refuse pre-existing unmanaged file")
	}
	if !strings.Contains(err.Error(), "unmanaged") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestInstall_BackupRescuesUnmanagedFile(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	claudePath := filepath.Join(home, ".claude", "commands", "fixture.md")
	codexDir := filepath.Join(home, ".codex", "skills", "fixture/")
	writeFixtureSkill(t, skillsRoot, "fixture", claudePath, codexDir)

	if err := os.MkdirAll(filepath.Dir(claudePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudePath, []byte("hand-copied\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &config.Registry{Managed: []string{"fixture"}}
	opts := Options{
		Target:           "claude",
		Backup:           true,
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}
	if err := One("fixture", reg, opts); err != nil {
		t.Fatalf("install with backup: %v", err)
	}
	// The new file is in place.
	body, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "claude payload") {
		t.Errorf("expected new payload, got: %q", string(body))
	}
	// A sibling .backup file exists.
	entries, err := os.ReadDir(filepath.Dir(claudePath))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Name() == filepath.Base(claudePath)+".backup" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a .backup file alongside %s", claudePath)
	}
}

func TestInstall_Managed_IdenticalExistingFileIsRecorded(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	claudePath := filepath.Join(home, ".claude", "commands", "fixture.md")
	codexDir := filepath.Join(home, ".codex", "skills", "fixture/")
	skillDir := writeFixtureSkill(t, skillsRoot, "fixture", claudePath, codexDir)

	if err := os.MkdirAll(filepath.Dir(claudePath), 0o755); err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(filepath.Join(skillDir, "payload", "claude", filepath.Base(claudePath)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(claudePath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &config.Registry{Managed: []string{"fixture"}}
	opts := Options{
		Target:           "claude",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}
	if err := One("fixture", reg, opts); err != nil {
		t.Fatalf("install identical existing file: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Skills["fixture"].Targets["claude"].Files) != 1 {
		t.Fatalf("expected identical existing file to be recorded, got %+v", s.Skills["fixture"].Targets)
	}
}

func TestInstall_RefusesCrossSkillCollision(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	claudePath := filepath.Join(home, ".claude", "commands", "fixture.md")
	codexDir := filepath.Join(home, ".codex", "skills", "fixture/")
	writeFixtureSkill(t, skillsRoot, "alpha", claudePath, codexDir)
	// Second fixture wants the *same* claude install path.
	writeFixtureSkill(t, skillsRoot, "beta", claudePath, filepath.Join(home, ".codex", "skills", "beta/"))

	reg := &config.Registry{Managed: []string{"alpha", "beta"}}
	opts := Options{
		Target:           "all",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}
	if err := One("alpha", reg, opts); err != nil {
		t.Fatalf("install alpha: %v", err)
	}
	err := One("beta", reg, opts)
	if err == nil {
		t.Fatalf("expected collision error")
	}
	if !strings.Contains(err.Error(), "collision") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestInstall_UninstallRoundTrip(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	claudePath := filepath.Join(home, ".claude", "commands", "fixture.md")
	codexDir := filepath.Join(home, ".codex", "skills", "fixture/")
	writeFixtureSkill(t, skillsRoot, "fixture", claudePath, codexDir)

	reg := &config.Registry{Managed: []string{"fixture"}}
	opts := Options{
		Target:           "all",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}
	if err := One("fixture", reg, opts); err != nil {
		t.Fatalf("install: %v", err)
	}
	if err := Uninstall("fixture"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(claudePath); err == nil {
		t.Errorf("claude file should be removed")
	}
	if _, err := os.Stat(filepath.Join(codexDir, "SKILL.md")); err == nil {
		t.Errorf("codex file should be removed")
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Skills["fixture"]; ok {
		t.Errorf("state should no longer record fixture")
	}
}

func TestInstall_LeavesLocallyModifiedFileOnUninstall(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	claudePath := filepath.Join(home, ".claude", "commands", "fixture.md")
	codexDir := filepath.Join(home, ".codex", "skills", "fixture/")
	writeFixtureSkill(t, skillsRoot, "fixture", claudePath, codexDir)

	reg := &config.Registry{Managed: []string{"fixture"}}
	opts := Options{
		Target:           "claude",
		RunningInstaller: "0.1.0",
		ManifestSchema:   1,
		SkillsRoot:       skillsRoot,
	}
	if err := One("fixture", reg, opts); err != nil {
		t.Fatal(err)
	}
	// Locally edit the installed file.
	if err := os.WriteFile(claudePath, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Uninstall("fixture"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	// The edited file should still be there.
	body, err := os.ReadFile(claudePath)
	if err != nil {
		t.Fatalf("expected locally-modified file to survive uninstall: %v", err)
	}
	if string(body) != "edited\n" {
		t.Errorf("file contents changed: %q", string(body))
	}
}

func TestInstall_DirectDelegatedPrivateMessage(t *testing.T) {
	home := withFakeHome(t)
	missingRepo := filepath.Join(home, "missing-private-repo")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"browse": {Repo: missingRepo, Ref: "main", Visibility: "private", Optional: true},
	}}
	err := One("browse", reg, Options{RunningInstaller: "0.1.0", ManifestSchema: 1})
	if err == nil {
		t.Fatal("expected delegated install error")
	}
	if !strings.Contains(err.Error(), "private/team-only") || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("expected private metadata hint, got: %v", err)
	}
}

func TestInstallAll_SkipsOptionalDelegatedButFailsStrict(t *testing.T) {
	home := withFakeHome(t)
	missingRepo := filepath.Join(home, "missing-private-repo")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"browse": {Repo: missingRepo, Ref: "main", Visibility: "private", Optional: true},
	}}
	var err error
	errOut := captureStderr(t, func() {
		err = All(reg, Options{RunningInstaller: "0.1.0", ManifestSchema: 1})
	})
	if err != nil {
		t.Fatalf("optional delegated skill should be skipped by default: %v", err)
	}
	if !strings.Contains(errOut, "skip: delegated browse: private/team-only optional entry is not installed") {
		t.Fatalf("expected skip output, got: %q", errOut)
	}
	if _, statErr := os.Stat(filepath.Join(home, ".cache", "mise-en-place", "repos", "browse")); !os.IsNotExist(statErr) {
		t.Fatalf("default install should not clone skipped private optional repo, stat err: %v", statErr)
	}
	if err := All(reg, Options{RunningInstaller: "0.1.0", ManifestSchema: 1, Strict: true}); err == nil {
		t.Fatal("expected strict install --all to fail on skipped delegated skill")
	}
}

func TestInstall_ExternalToolAlreadyPresentIsRecorded(t *testing.T) {
	home := withFakeHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	toolPath := writeFakeExecutable(t, bin, "markitdown", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin)

	reg := &config.Registry{ExternalTools: map[string]config.ExternalToolSpec{
		"markitdown": {
			Executable: "markitdown",
			Manager:    "pipx",
			Package:    "markitdown[all]",
			Optional:   true,
			RequiredBy: []string{"ado-query"},
		},
	}}
	if err := One("markitdown", reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("install external tool: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := s.ExternalTools["markitdown"]
	if !ok {
		t.Fatalf("markitdown not recorded: %+v", s.ExternalTools)
	}
	if rec.Path != toolPath || rec.Installed {
		t.Fatalf("bad external tool record: %+v", rec)
	}
}

func TestInstall_ExternalToolMissingUsesPipx(t *testing.T) {
	home := withFakeHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(home, "pipx.log")
	writeFakeExecutable(t, bin, "pipx", `#!/bin/sh
echo "$@" > "`+logPath+`"
/bin/cat > "`+filepath.Join(bin, "markitdown")+`" <<'EOF'
#!/bin/sh
exit 0
EOF
/bin/chmod 755 "`+filepath.Join(bin, "markitdown")+`"
`)
	t.Setenv("PATH", bin)

	reg := &config.Registry{ExternalTools: map[string]config.ExternalToolSpec{
		"markitdown": {
			Executable: "markitdown",
			Manager:    "pipx",
			Package:    "markitdown[all]",
			Optional:   true,
		},
	}}
	if err := One("markitdown", reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("install external tool: %v", err)
	}
	body, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(body)); got != "install markitdown[all]" {
		t.Fatalf("unexpected pipx call: %q", got)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !s.ExternalTools["markitdown"].Installed {
		t.Fatalf("expected installed=true: %+v", s.ExternalTools["markitdown"])
	}
}

func TestInstall_ExternalToolTargetCodexSkips(t *testing.T) {
	home := withFakeHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	reg := &config.Registry{ExternalTools: map[string]config.ExternalToolSpec{
		"markitdown": {
			Executable:       "markitdown",
			Manager:          "pipx",
			Package:          "markitdown[all]",
			InstallByDefault: true,
			Optional:         true,
		},
	}}
	if err := All(reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install all target codex: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.ExternalTools) != 0 {
		t.Fatalf("external tools should not be recorded for codex target: %+v", s.ExternalTools)
	}
}

func TestInstallAll_ExternalToolOptionalFailureWarnsButStrictFails(t *testing.T) {
	home := withFakeHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	reg := &config.Registry{ExternalTools: map[string]config.ExternalToolSpec{
		"markitdown": {
			Executable:       "markitdown",
			Manager:          "pipx",
			Package:          "markitdown[all]",
			InstallByDefault: true,
			Optional:         true,
		},
	}}
	if err := All(reg, Options{Target: "all"}); err != nil {
		t.Fatalf("optional missing external tool should warn, not fail: %v", err)
	}
	if err := All(reg, Options{Target: "all", Strict: true}); err == nil {
		t.Fatal("expected strict install --all to fail on missing external tool")
	}
}

func TestInstall_ExternalToolDirectMissingPipxFailsClearly(t *testing.T) {
	home := withFakeHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	reg := &config.Registry{ExternalTools: map[string]config.ExternalToolSpec{
		"markitdown": {
			Executable: "markitdown",
			Manager:    "pipx",
			Package:    "markitdown[all]",
			Optional:   true,
		},
	}}
	err := One("markitdown", reg, Options{Target: "tools"})
	if err == nil || !strings.Contains(err.Error(), "pipx not found") {
		t.Fatalf("expected pipx guidance, got %v", err)
	}
}

func TestDoctorAndList_ExternalTools(t *testing.T) {
	home := withFakeHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakeExecutable(t, bin, "markitdown", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin)

	reg := &config.Registry{ExternalTools: map[string]config.ExternalToolSpec{
		"markitdown": {
			Executable: "markitdown",
			Manager:    "pipx",
			Package:    "markitdown[all]",
			Optional:   true,
			RequiredBy: []string{"ado-query"},
		},
	}}
	var doctorOut bytes.Buffer
	if err := Doctor(&doctorOut, reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("doctor: %v\n%s", err, doctorOut.String())
	}
	if !strings.Contains(doctorOut.String(), "ok: external tool markitdown found") {
		t.Fatalf("doctor output missing external tool ok:\n%s", doctorOut.String())
	}

	s := state.Empty()
	var listOut bytes.Buffer
	PrintList(&listOut, s, reg)
	if !strings.Contains(listOut.String(), "markitdown") || !strings.Contains(listOut.String(), "required by: ado-query") {
		t.Fatalf("list output missing external tool details:\n%s", listOut.String())
	}
}

func TestInventoryVisibleSkills_CodexClaudeAndCommandsIgnoreHiddenEntries(t *testing.T) {
	home := withFakeHome(t)
	codexRoot := filepath.Join(home, ".codex", "skills")
	claudeRoot := filepath.Join(home, ".claude", "skills")
	commandsRoot := filepath.Join(home, ".claude", "commands")

	writeVisibleSkill(t, codexRoot, "relay")
	writeVisibleSkill(t, claudeRoot, "feature:implement")
	writeVisibleClaudeCommand(t, commandsRoot, "export-to-codex")
	writeVisibleSkill(t, codexRoot, ".system")
	writeVisibleSkill(t, claudeRoot, ".hidden")
	writeVisibleClaudeCommand(t, commandsRoot, ".hidden-command")
	if err := os.WriteFile(filepath.Join(claudeRoot, "archive.zip"), []byte("not a skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	visible, err := inventoryVisibleSkills()
	if err != nil {
		t.Fatalf("inventory: %v", err)
	}
	if !visible["relay"][visibleHostCodex] {
		t.Fatalf("Codex relay skill missing from inventory: %+v", visible)
	}
	if !visible["feature:implement"][visibleHostClaude] {
		t.Fatalf("Claude feature skill missing from inventory: %+v", visible)
	}
	if !visible["export-to-codex"][visibleHostClaude] {
		t.Fatalf("Claude command missing from inventory: %+v", visible)
	}
	for _, hidden := range []string{".system", ".hidden", ".hidden-command"} {
		if _, ok := visible[hidden]; ok {
			t.Fatalf("hidden entry %s should not be inventoried: %+v", hidden, visible)
		}
	}
}

func TestDoctor_VisibleOrphanReportsIndependentDependencies(t *testing.T) {
	home := withFakeHome(t)
	visiblePath := writeVisibleSkill(t, filepath.Join(home, ".codex", "skills"), "visible-alias")
	agentPath := filepath.Join(home, ".codex", "skills", "visible-alias", "agents", "openai.yaml")
	scriptPath := filepath.Join(home, ".codex", "skills", "visible-alias", "scripts", "helper.py")
	claudePath := filepath.Join(home, ".claude", "skills", "visible-alias", "SKILL.md")
	toolPath := filepath.Join(home, ".local", "bin", "installer-cli")
	repo := writeDoctorContractRepo(t, home, "owner", map[string][]string{
		"claude": {claudePath},
		"codex":  {visiblePath, agentPath, scriptPath},
		"tools":  {toolPath},
	}, []config.SetupCapability{config.CapabilityQuery}, []config.SetupRequirement{
		{
			Kind:        config.SetupEnv,
			Env:         "DOCTOR_TOKEN",
			ValueClass:  config.ValueSecret,
			RequiredFor: []config.SetupCapability{config.CapabilityQuery},
		},
		{
			Kind:        config.SetupExecutable,
			Executable:  "support-cli",
			RequiredFor: []config.SetupCapability{config.CapabilityQuery},
		},
		{
			Kind:        config.SetupGitHubCLIAuth,
			RequiredFor: []config.SetupCapability{config.CapabilityQuery},
		},
	})
	bin := filepath.Join(home, "doctor-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFakeExecutable(t, bin, "gh", "#!/bin/sh\nexit 1\n")
	writeFakeExecutable(t, bin, "pipx", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin:/usr/sbin:/sbin")
	t.Setenv("DOCTOR_TOKEN", "")

	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"owner": {
			Repo:       repo,
			Ref:        "main",
			Visibility: "private",
			Optional:   true,
			Provides:   []string{"visible-alias"},
			Tools: []config.DelegatedToolSpec{{
				Executable: "owner-tool",
				Manager:    "pipx",
				Package:    "owner-tool",
			}},
		},
	}}
	var out bytes.Buffer
	if err := Doctor(&out, reg, Options{Target: "all"}); err != nil {
		t.Fatalf("visible orphan findings should remain warnings: %v\n%s", err, out.String())
	}
	text := out.String()
	for _, want := range []string{
		"state is absent for visible skill or command visible-alias",
		"codex target missing " + agentPath,
		"codex target missing " + scriptPath,
		"tools target missing " + toolPath,
		"missing delegated tool executable owner-tool on PATH",
		"environment variable DOCTOR_TOKEN is not set",
		"executable support-cli is not on PATH",
		"gh auth status failed; run gh auth login",
		"summary: 0 issue(s), 8 warning(s)",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("doctor output missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "claude target missing "+claudePath) {
		t.Fatalf("non-visible Claude host should not be checked:\n%s", text)
	}
	if got := strings.Count(text, "repair with: mise-en-place install owner"); got != 5 {
		t.Fatalf("expected repair command on state and four dependency warnings, got %d:\n%s", got, text)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "doctor-installer.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(logBody); got != "plan:all\n" {
		t.Fatalf("delegated contract should resolve exactly once, got log:\n%s", got)
	}
}

func TestDoctor_VisibleOrphanBrowseReportsAbsentStateAndMissingPipxCLI(t *testing.T) {
	home := withFakeHome(t)
	visiblePath := writeVisibleSkill(t, filepath.Join(home, ".codex", "skills"), "browse")
	repo := writeDoctorContractRepo(t, home, "browse", map[string][]string{
		"codex": {visiblePath},
	}, nil, nil)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "git-only-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"browse": {
			Repo:       repo,
			Ref:        "main",
			Visibility: "private",
			Optional:   true,
			Tools: []config.DelegatedToolSpec{{
				Executable: "browse",
				Manager:    "pipx",
				Package:    "browse",
			}},
		},
	}}
	var out bytes.Buffer
	if err := Doctor(&out, reg, Options{Target: "all"}); err != nil {
		t.Fatalf("doctor: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"state is absent for visible skill or command browse",
		"pipx not found",
		"missing delegated tool executable browse on PATH",
		"summary: 0 issue(s), 3 warning(s)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out.String())
		}
	}
}

func TestDoctor_VisibleOrphanNPXADOQueryReportsInstallerOwnedCLI(t *testing.T) {
	home := withFakeHome(t)
	visiblePath := writeVisibleSkill(t, filepath.Join(home, ".codex", "skills"), "npx-ado-query")
	toolPath := filepath.Join(home, ".local", "bin", "npx-ado-query")
	repo := writeDoctorContractRepo(t, home, "npx-ado-query", map[string][]string{
		"codex": {visiblePath},
		"tools": {toolPath},
	}, nil, nil)
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"npx-ado-query": {
			Repo:       repo,
			Ref:        "main",
			Visibility: "private",
			Optional:   true,
		},
	}}
	var out bytes.Buffer
	if err := Doctor(&out, reg, Options{Target: "all"}); err != nil {
		t.Fatalf("doctor: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"state is absent for visible skill or command npx-ado-query",
		"tools target missing " + toolPath,
		"repair with: mise-en-place install npx-ado-query",
		"summary: 0 issue(s), 2 warning(s)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out.String())
		}
	}
}

func TestDoctor_ProvidedAliasesActivateOwningContract(t *testing.T) {
	cases := []struct {
		owner      string
		provided   []string
		visible    string
		host       string
		visibility string
		optional   bool
	}{
		{owner: "convo-relay", provided: []string{"relay", "relay:steer"}, visible: "relay", host: visibleHostCodex, visibility: "private", optional: true},
		{owner: "convo-porter", provided: []string{"export-to-claude", "export-to-codex"}, visible: "export-to-codex", host: visibleHostClaude},
		{owner: "feature-implement", provided: []string{"feature", "feature:implement"}, visible: "feature:implement", host: visibleHostCodex},
	}
	for _, tc := range cases {
		t.Run(tc.owner, func(t *testing.T) {
			home := withFakeHome(t)
			var visiblePath string
			if tc.owner == "convo-porter" {
				visiblePath = writeVisibleClaudeCommand(t, filepath.Join(home, ".claude", "commands"), tc.visible)
			} else if tc.host == visibleHostClaude {
				visiblePath = writeVisibleSkill(t, filepath.Join(home, ".claude", "skills"), tc.visible)
			} else {
				visiblePath = writeVisibleSkill(t, filepath.Join(home, ".codex", "skills"), tc.visible)
			}
			repo := writeDoctorContractRepo(t, home, tc.owner, map[string][]string{
				tc.host: {visiblePath},
			}, nil, nil)
			reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
				tc.owner: {
					Repo:       repo,
					Ref:        "main",
					Visibility: tc.visibility,
					Optional:   tc.optional,
					Provides:   tc.provided,
				},
			}}
			var out bytes.Buffer
			if err := Doctor(&out, reg, Options{Target: "all"}); err != nil {
				t.Fatalf("doctor: %v\n%s", err, out.String())
			}
			if !strings.Contains(out.String(), "state is absent for visible skill or command "+tc.visible) {
				t.Fatalf("provided alias did not activate owner:\n%s", out.String())
			}
			if !strings.Contains(out.String(), "mise-en-place install "+tc.owner) {
				t.Fatalf("owner remediation missing:\n%s", out.String())
			}
		})
	}
}

func TestDoctor_SkipsUninstalledPrivateOptionalDelegated(t *testing.T) {
	home := withFakeHome(t)
	writeVisibleSkill(t, filepath.Join(home, ".codex", "skills"), "unknown-skill")
	writeVisibleSkill(t, filepath.Join(home, ".codex", "skills"), ".browse")
	missingRepo := filepath.Join(home, "missing-private-repo")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"browse": {Repo: missingRepo, Ref: "main", Visibility: "private", Optional: true},
	}}
	var out bytes.Buffer
	if err := Doctor(&out, reg, Options{Target: "all"}); err != nil {
		t.Fatalf("doctor should skip uninstalled private optional delegated repo: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "skip: delegated browse: private/team-only optional entry is not installed; install it by name to require access") {
		t.Fatalf("expected skip output, got:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "summary: 0 issue(s), 0 warning(s)") {
		t.Fatalf("skip should not count as issue or warning:\n%s", out.String())
	}
	if _, statErr := os.Stat(filepath.Join(home, ".cache", "mise-en-place", "repos", "browse")); !os.IsNotExist(statErr) {
		t.Fatalf("doctor should not clone skipped private optional repo, stat err: %v", statErr)
	}
}

func TestHealth_IgnoresUninstalledPrivateOptionalDelegated(t *testing.T) {
	home := withFakeHome(t)
	missingRepo := filepath.Join(home, "missing-private-repo")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"browse": {Repo: missingRepo, Ref: "main", Visibility: "private", Optional: true},
	}}
	outcome := EvaluateSetup(reg, Options{Target: "all"}, SetupOptions{InstalledOnly: true})
	if outcome.Kind != SetupSatisfied || len(outcome.Warnings) != 0 || len(outcome.Errors) != 0 {
		t.Fatalf("health setup should only inspect installed skills, got %+v", outcome)
	}
	if _, statErr := os.Stat(filepath.Join(home, ".cache", "mise-en-place", "repos", "browse")); !os.IsNotExist(statErr) {
		t.Fatalf("health should not clone uninstalled private optional repo, stat err: %v", statErr)
	}
}

func writeSetupFixtureSkill(t *testing.T, root, name, envName string, capabilities []string) {
	t.Helper()
	skillDir := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Join(skillDir, "codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "codex", "SKILL.md"), []byte("# setup fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var caps strings.Builder
	for _, capability := range capabilities {
		caps.WriteString("  - ")
		caps.WriteString(capability)
		caps.WriteString("\n")
	}
	manifest := `name: ` + name + `
version: 0.1.0
manifest_schema: 1
min_installer: "0.0.0"
capabilities:
` + caps.String() + `targets:
  codex:
    type: skill_dir
    payload: codex
    install_to: ~/.codex/skills/` + name + `
setup:
  - kind: env
    env: ` + envName + `
    value_class: secret
    required_for:
      - query
`
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSetup_ManagedEnvMissing(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeSetupFixtureSkill(t, skillsRoot, "fixture", "FIXTURE_TOKEN", []string{"query"})

	reg := &config.Registry{Managed: []string{"fixture"}}
	outcome := EvaluateSetup(reg, Options{Target: "codex", SkillsRoot: skillsRoot}, SetupOptions{})
	if outcome.Kind != SetupIncomplete {
		t.Fatalf("kind = %s, want %s: %+v", outcome.Kind, SetupIncomplete, outcome)
	}
	if len(outcome.Results) != 1 || outcome.Results[0].State != SetupMissing {
		t.Fatalf("results = %+v", outcome.Results)
	}
	if !strings.Contains(outcome.Results[0].Remediation, "FIXTURE_TOKEN") {
		t.Fatalf("missing remediation: %+v", outcome.Results[0])
	}
}

func TestSetup_RenamedSkillUsesCanonicalManifest(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeSetupFixtureSkill(t, skillsRoot, "pr", "PR_TOKEN", []string{"query"})

	reg := &config.Registry{
		Managed: []string{"pr"},
		Renames: map[string]string{"review-pr": "pr"},
	}
	outcome := EvaluateSetup(reg, Options{Target: "codex", SkillsRoot: skillsRoot}, SetupOptions{
		Skill: "review-pr",
	})
	if outcome.Kind != SetupIncomplete {
		t.Fatalf("kind = %s, want %s: %+v", outcome.Kind, SetupIncomplete, outcome)
	}
	if len(outcome.Results) != 1 || len(outcome.Results[0].Origins) != 1 || outcome.Results[0].Origins[0].Skill != "pr" {
		t.Fatalf("expected canonical pr origin, got %+v", outcome.Results)
	}
}

func TestSetup_DedupesSharedRequirements(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeSetupFixtureSkill(t, skillsRoot, "alpha", "SHARED_TOKEN", []string{"query"})
	writeSetupFixtureSkill(t, skillsRoot, "beta", "SHARED_TOKEN", []string{"query"})

	reg := &config.Registry{Managed: []string{"alpha", "beta"}}
	outcome := EvaluateSetup(reg, Options{Target: "codex", SkillsRoot: skillsRoot}, SetupOptions{})
	if outcome.Kind != SetupIncomplete {
		t.Fatalf("kind = %s, want %s", outcome.Kind, SetupIncomplete)
	}
	if len(outcome.Results) != 1 {
		t.Fatalf("expected deduped single result, got %+v", outcome.Results)
	}
	if len(outcome.Results[0].Origins) != 2 {
		t.Fatalf("expected both origins, got %+v", outcome.Results[0].Origins)
	}
}

func TestSetup_CapabilityFilterWithNoRequirementsIsSatisfied(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	skillDir := filepath.Join(skillsRoot, "fixture")
	if err := os.MkdirAll(filepath.Join(skillDir, "codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "codex", "SKILL.md"), []byte("# fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte(`name: fixture
version: 0.1.0
manifest_schema: 1
min_installer: "0.0.0"
capabilities:
  - deploy
targets:
  codex:
    type: skill_dir
    payload: codex
    install_to: ~/.codex/skills/fixture
`), 0o644); err != nil {
		t.Fatal(err)
	}

	reg := &config.Registry{Managed: []string{"fixture"}}
	outcome := EvaluateSetup(reg, Options{Target: "codex", SkillsRoot: skillsRoot}, SetupOptions{
		Skill:      "fixture",
		Capability: config.CapabilityDeploy,
	})
	if outcome.Kind != SetupSatisfied || len(outcome.Results) != 0 {
		t.Fatalf("expected satisfied empty plan, got %+v", outcome)
	}
}

func writeDelegatedRepo(t *testing.T, root, name string, behavior string) string {
	t.Helper()
	repo := filepath.Join(root, name+"-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
set -eu
op=install
target=all
install_root="$HOME"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --plan) op=plan ;;
    --install) op=install ;;
    --uninstall) op=uninstall ;;
    --target) shift; target="$1" ;;
    --install-root) shift; install_root="$1" ;;
    --json) ;;
  esac
  shift
done
	log="$HOME/installer.log"
echo "$op:$target" >> "$log"
file="$install_root/.codex/skills/` + name + `/SKILL.md"
target_key=codex
if [ "` + behavior + `" = "agy" ] && [ "$target" = "agy" ]; then
  file="$install_root/.gemini/config/skills/` + name + `/SKILL.md"
  target_key=agy
fi
extra=""
if [ "` + behavior + `" = "agy" ] && [ "$op" = "plan" ] && [ "$target" = "all" ]; then
  extra=',"agy":{"files":[{"path":"'"$install_root"'/.gemini/config/skills/` + name + `/SKILL.md"}]}'
fi
json_name="` + name + `"
case "` + behavior + `" in
  bad-json)
    echo "not json"
    exit 0
    ;;
  outside-root)
    file="$HOME/outside-root/SKILL.md"
    ;;
  wrong-name)
    json_name="wrong"
    ;;
esac
if [ "$op" = "install" ]; then
  mkdir -p "$(dirname "$file")"
  printf '# delegated ` + name + `\n' > "$file"
  if [ "` + behavior + `" = "executable-file" ]; then
    chmod 755 "$file"
  fi
fi
if [ "$op" = "uninstall" ]; then
  rm -f "$file"
fi
sha=""
if [ -f "$file" ]; then
  sha=$(shasum -a 256 "$file" | awk '{print $1}')
fi
if [ "$op" = "install" ]; then
  printf '{"schema":1,"name":"%s","version":"0.2.0","operation":"%s","kind":"delegated","capabilities":["query"],"setup":[{"kind":"env","env":"DELEGATED_TOKEN","value_class":"secret","required_for":["query"]}],"targets":{"%s":{"files":[{"path":"%s","sha256":"%s"}]}},"warnings":[]}\n' "$json_name" "$op" "$target_key" "$file" "$sha"
else
  printf '{"schema":1,"name":"%s","version":"0.2.0","operation":"%s","kind":"delegated","capabilities":["query"],"setup":[{"kind":"env","env":"DELEGATED_TOKEN","value_class":"secret","required_for":["query"]}],"targets":{"%s":{"files":[{"path":"%s"}]}%s},"warnings":[]}\n' "$json_name" "$op" "$target_key" "$file" "$extra"
fi
`
	if err := os.WriteFile(filepath.Join(repo, "install-skill.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "init", "-b", "main")
	run(t, repo, "git", "config", "user.email", "test@example.com")
	run(t, repo, "git", "config", "user.name", "Test")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "init")
	return repo
}

func writeDoctorContractRepo(
	t *testing.T,
	root string,
	name string,
	targets map[string][]string,
	capabilities []config.SetupCapability,
	setup []config.SetupRequirement,
) string {
	t.Helper()
	repo := filepath.Join(root, name+"-doctor-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	contractTargets := make(map[string]delegatedTargetResult, len(targets))
	for targetName, paths := range targets {
		target := delegatedTargetResult{}
		for _, path := range paths {
			target.Files = append(target.Files, delegatedFileResult{Path: path})
		}
		contractTargets[targetName] = target
	}
	contract := delegatedResult{
		Schema:       1,
		Name:         name,
		Version:      "0.1.0",
		Operation:    "plan",
		Kind:         "delegated",
		Capabilities: capabilities,
		Setup:        setup,
		Targets:      contractTargets,
		Warnings:     []string{},
	}
	body, err := json.Marshal(contract)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "doctor-plan.json"), append(body, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
set -eu
target=all
while [ "$#" -gt 0 ]; do
  case "$1" in
    --target) shift; target="$1" ;;
  esac
  shift
done
printf 'plan:%s\n' "$target" >> "$HOME/doctor-installer.log"
script_dir=${0%/*}
exec /bin/cat "$script_dir/doctor-plan.json"
`
	if err := os.WriteFile(filepath.Join(repo, "install-skill.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "init", "-b", "main")
	run(t, repo, "git", "config", "user.email", "test@example.com")
	run(t, repo, "git", "config", "user.name", "Test")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "init")
	return repo
}

func writeVisibleSkill(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name, "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeVisibleClaudeCommand(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# "+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func writeDelegatedInstallerToolRepo(t *testing.T, root, name string) string {
	t.Helper()
	repo := filepath.Join(root, name+"-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
set -eu
op=install
target=all
install_root="$HOME"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --plan) op=plan ;;
    --install) op=install ;;
    --uninstall) op=uninstall ;;
    --target) shift; target="$1" ;;
    --install-root) shift; install_root="$1" ;;
    --json) ;;
  esac
  shift
done
log="$HOME/installer.log"
echo "$op:$target" >> "$log"
codex_file="$install_root/.codex/skills/` + name + `/SKILL.md"
tool_file="$install_root/.local/bin/` + name + `"
include_codex=0
include_tools=0
case "$target" in
  all|codex)
    include_codex=1
    include_tools=1
    ;;
  tools)
    include_tools=1
    ;;
esac
if [ "$op" = "install" ]; then
  if [ "$include_codex" = "1" ]; then
    mkdir -p "$(dirname "$codex_file")"
    printf '# delegated ` + name + `\n' > "$codex_file"
  fi
  if [ "$include_tools" = "1" ]; then
    mkdir -p "$(dirname "$tool_file")"
    printf '#!/bin/sh\nprintf delegated-tool\n' > "$tool_file"
    chmod 755 "$tool_file"
  fi
fi
if [ "$op" = "uninstall" ]; then
  rm -f "$codex_file" "$tool_file"
fi
codex_sha=""
tool_sha=""
if [ -f "$codex_file" ]; then
  codex_sha=$(shasum -a 256 "$codex_file" | awk '{print $1}')
fi
if [ -f "$tool_file" ]; then
  tool_sha=$(shasum -a 256 "$tool_file" | awk '{print $1}')
fi
printf '{"schema":1,"name":"` + name + `","version":"0.2.0","operation":"%s","kind":"delegated","capabilities":["query"],"setup":[{"kind":"env","env":"DELEGATED_TOKEN","value_class":"secret","required_for":["query"]}],"targets":{' "$op"
sep=""
if [ "$include_codex" = "1" ]; then
  printf '%s"codex":{"files":[{"path":"%s"' "$sep" "$codex_file"
  if [ "$op" = "install" ]; then
    printf ',"sha256":"%s"' "$codex_sha"
  fi
  printf '}]}'
  sep=","
fi
if [ "$include_tools" = "1" ]; then
  printf '%s"tools":{"files":[{"path":"%s"' "$sep" "$tool_file"
  if [ "$op" = "install" ]; then
    printf ',"sha256":"%s"' "$tool_sha"
  fi
  printf '}]}'
fi
printf '},"warnings":[]}\n'
`
	if err := os.WriteFile(filepath.Join(repo, "install-skill.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "init", "-b", "main")
	run(t, repo, "git", "config", "user.email", "test@example.com")
	run(t, repo, "git", "config", "user.name", "Test")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "init")
	return repo
}

func run(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

func TestInstall_DelegatedRunsPlanBeforeInstall(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "installer.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(logBody); got != "plan:codex\ninstall:codex\n" {
		t.Fatalf("unexpected installer order:\n%s", got)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if sk.Kind != "delegated" || sk.Repo != repo || sk.Ref != "main" || sk.Version != "0.2.0" {
		t.Fatalf("bad delegated state: %+v", sk)
	}
}

func TestInstall_DelegatedPipxToolInstallsFromResolvedCheckout(t *testing.T) {
	home := withFakeHome(t)
	bin := withFakePipx(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "pipx",
				Package:     "delegated",
				InstallFrom: "checkout",
			}},
		},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "pipx.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logBody), "install --force "+filepath.Join(home, ".cache", "mise-en-place", "repos", "delegated")) {
		t.Fatalf("pipx should install from resolved checkout, got:\n%s", logBody)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if len(sk.Tools) != 1 || sk.Tools[0].Executable != "delegated" || sk.Tools[0].Path != filepath.Join(bin, "delegated") {
		t.Fatalf("bad delegated tool state: %+v", sk.Tools)
	}
	if len(sk.Targets["codex"].Files) != 1 {
		t.Fatalf("codex target should still be recorded: %+v", sk.Targets)
	}
}

func TestInstall_DelegatedPipxToolTargetToolsSkipsInstaller(t *testing.T) {
	home := withFakeHome(t)
	withFakePipx(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	pyproject := `[project]
name = "delegated"
version = "0.7.0"
`
	if err := os.WriteFile(filepath.Join(repo, "pyproject.toml"), []byte(pyproject), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "add pyproject")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable: "delegated",
				Manager:    "pipx",
				Package:    "delegated",
			}},
		},
	}}
	if err := One("delegated", reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("install delegated tools: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "installer.log")); !os.IsNotExist(err) {
		t.Fatalf("target tools should not run delegated installer, stat err: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if sk.Version != "0.7.0" {
		t.Fatalf("expected pyproject version for tools-only install, got %+v", sk)
	}
	if len(sk.Targets) != 0 || len(sk.Tools) != 1 {
		t.Fatalf("expected only delegated tool state, got targets=%+v tools=%+v", sk.Targets, sk.Tools)
	}
}

func TestInstall_DelegatedInstallerOwnedToolTargetRunsInstaller(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedInstallerToolRepo(t, home, "delegated")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("install delegated tools: %v", err)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "installer.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(logBody); got != "plan:tools\ninstall:tools\n" {
		t.Fatalf("target tools should run delegated installer, got:\n%s", got)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if len(sk.Tools) != 0 {
		t.Fatalf("installer-owned tool should not use pipx tool state: %+v", sk.Tools)
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	files := sk.Targets["tools"].Files
	if len(files) != 1 || files[0].Path != filepath.Join(realHome, ".local", "bin", "delegated") {
		t.Fatalf("expected installer-owned tools target, got %+v", sk.Targets)
	}
}

func TestInstall_DelegatedInstallerCanReturnToolsWithCodexTarget(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedInstallerToolRepo(t, home, "delegated")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated codex: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if len(sk.Targets["codex"].Files) != 1 || len(sk.Targets["tools"].Files) != 1 {
		t.Fatalf("expected codex and tools targets, got %+v", sk.Targets)
	}
}

func TestUpgrade_DelegatedInstallerOwnedToolReinstallsWhenFileMissing(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedInstallerToolRepo(t, home, "delegated")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("install delegated tools: %v", err)
	}
	if err := os.Remove(filepath.Join(home, ".local", "bin", "delegated")); err != nil {
		t.Fatal(err)
	}
	if err := Upgrade("delegated", reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("upgrade delegated tools: %v", err)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "installer.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(logBody), "install:tools"); got != 2 {
		t.Fatalf("expected upgrade to reinstall missing installer-owned tool, got %d installs:\n%s", got, logBody)
	}
}

func TestDoctor_DelegatedInstallerOwnedToolUsesContractAndState(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedInstallerToolRepo(t, home, "delegated")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("install delegated tools: %v", err)
	}
	var out bytes.Buffer
	if err := Doctor(&out, reg, Options{Target: "tools"}); err != nil {
		t.Fatalf("doctor delegated tools: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "pipx") {
		t.Fatalf("installer-owned tools should not emit pipx guidance:\n%s", out.String())
	}
	if err := os.Remove(filepath.Join(home, ".local", "bin", "delegated")); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := Doctor(&out, reg, Options{Target: "tools"})
	if err == nil || !strings.Contains(out.String(), "tools target missing") {
		t.Fatalf("expected missing installer-owned tool error, err=%v out=\n%s", err, out.String())
	}
}

func TestDoctor_DelegatedPipxToolReportsMissingExecutable(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable: "delegated",
				Manager:    "pipx",
				Package:    "delegated",
			}},
		},
	}}
	var out bytes.Buffer
	err := Doctor(&out, reg, Options{Target: "tools"})
	if err == nil || !strings.Contains(out.String(), "missing delegated tool executable delegated") {
		t.Fatalf("expected delegated tool doctor error, err=%v out=\n%s", err, out.String())
	}
}

func TestUpgrade_DelegatedPipxToolReinstallsWhenExecutableMissing(t *testing.T) {
	home := withFakeHome(t)
	bin := withFakePipx(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable: "delegated",
				Manager:    "pipx",
				Package:    "delegated",
			}},
		},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	if err := os.Remove(filepath.Join(bin, "delegated")); err != nil {
		t.Fatal(err)
	}
	if err := Upgrade("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("upgrade delegated: %v", err)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "pipx.log"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(logBody), "install --force"); got != 2 {
		t.Fatalf("expected upgrade to reinstall missing delegated tool, got %d installs:\n%s", got, logBody)
	}
}

func TestUninstall_DelegatedPipxToolCallsPipxUninstall(t *testing.T) {
	home := withFakeHome(t)
	withFakePipx(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable: "delegated",
				Manager:    "pipx",
				Package:    "delegated",
			}},
		},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	if err := Uninstall("delegated"); err != nil {
		t.Fatalf("uninstall delegated: %v", err)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "pipx.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logBody), "uninstall delegated") {
		t.Fatalf("expected pipx uninstall, got:\n%s", logBody)
	}
}

func TestInstall_DelegatedUvToolInstallsWithManagedPython(t *testing.T) {
	home := withFakeHome(t)
	bin := withFakeUv(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "uv",
				Package:     "delegated",
				InstallFrom: "checkout",
				Python:      "3.12",
			}},
		},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated via uv: %v", err)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "uv.log"))
	if err != nil {
		t.Fatal(err)
	}
	checkoutDir := filepath.Join(home, ".cache", "mise-en-place", "repos", "delegated")
	wantCmd := "tool install --force --reinstall --python 3.12 --python-preference only-managed " + checkoutDir
	if !strings.Contains(string(logBody), wantCmd) {
		t.Fatalf("uv.log missing %q, got:\n%s", wantCmd, logBody)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if len(sk.Tools) != 1 || sk.Tools[0].Manager != "uv" || sk.Tools[0].Python != "3.12" || sk.Tools[0].Path != filepath.Join(bin, "delegated") {
		t.Fatalf("bad uv delegated tool state: %+v", sk.Tools)
	}
	var listOut bytes.Buffer
	PrintList(&listOut, s, reg)
	if !strings.Contains(listOut.String(), "uv tools") || strings.Contains(listOut.String(), "pipx tools") {
		t.Fatalf("expected uv tools label in PrintList, got:\n%s", listOut.String())
	}
}

func TestInstall_DelegatedUvMissingPreflightFailsBeforeMutation(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "git-only-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "uv",
				Package:     "delegated",
				InstallFrom: "checkout",
				Python:      "3.12",
			}},
		},
	}}
	err = One("delegated", reg, Options{Target: "codex"})
	if err == nil || !strings.Contains(err.Error(), "uv not found; install with: brew install uv") || !strings.Contains(err.Error(), "https://astral.sh/uv/install.sh") {
		t.Fatalf("expected uv remediation error, got: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "skills", "delegated", "SKILL.md")); !os.IsNotExist(err) {
		t.Fatalf("skill file should not be created when uv preflight fails, stat err: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Skills["delegated"]; ok {
		t.Fatalf("state should not record delegated skill on preflight failure: %+v", s.Skills["delegated"])
	}
}

func TestDelegatedToolsCurrent_DetectsManagerAndPythonDrift(t *testing.T) {
	home := withFakeHome(t)
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := writeFakeExecutable(t, bin, "delegated", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", bin)

	spec := []config.DelegatedToolSpec{{
		Executable: "delegated",
		Manager:    "uv",
		Package:    "delegated",
		Python:     "3.12",
	}}
	current := []state.DelegatedTool{{
		Executable: "delegated",
		Path:       exe,
		Manager:    "uv",
		Package:    "delegated",
		Python:     "3.12",
		Installed:  true,
	}}
	if !delegatedToolsCurrent(spec, current) {
		t.Fatal("expected matching uv tool to be current")
	}

	managerDrift := []state.DelegatedTool{{
		Executable: "delegated",
		Path:       exe,
		Manager:    "pipx",
		Package:    "delegated",
		Python:     "3.12",
		Installed:  true,
	}}
	if delegatedToolsCurrent(spec, managerDrift) {
		t.Fatal("expected manager drift to report not current")
	}

	pythonDrift := []state.DelegatedTool{{
		Executable: "delegated",
		Path:       exe,
		Manager:    "uv",
		Package:    "delegated",
		Python:     "3.11",
		Installed:  true,
	}}
	if delegatedToolsCurrent(spec, pythonDrift) {
		t.Fatal("expected python drift to report not current")
	}
}

func TestUpgrade_DelegatedPipxToUvMigratesAtomically(t *testing.T) {
	home := withFakeHome(t)
	withNonInteractiveStdin(t)
	bin := withFakeManagers(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")

	pipxReg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "pipx",
				Package:     "delegated",
				InstallFrom: "checkout",
			}},
		},
	}}
	if err := One("delegated", pipxReg, Options{Target: "codex"}); err != nil {
		t.Fatalf("initial pipx install: %v", err)
	}

	// Also change the skill payload to verify unmodified owned files upgrade in place.
	scriptPath := filepath.Join(repo, "install-skill.sh")
	body, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.ReplaceAll(string(body), "# delegated delegated\\n", "# delegated delegated v2\\n")
	if updated == string(body) {
		t.Fatal("failed to update skill fixture content")
	}
	if err := os.WriteFile(scriptPath, []byte(updated), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "update skill")

	uvReg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "uv",
				Package:     "delegated",
				InstallFrom: "checkout",
				Python:      "3.12",
			}},
		},
	}}
	if err := Upgrade("delegated", uvReg, Options{Target: "codex"}); err != nil {
		t.Fatalf("upgrade pipx -> uv: %v", err)
	}

	skillBody, err := os.ReadFile(filepath.Join(home, ".codex", "skills", "delegated", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(skillBody) != "# delegated delegated v2\n" {
		t.Fatalf("expected skill content updated in place, got %q", string(skillBody))
	}

	logBody, err := os.ReadFile(filepath.Join(home, "manager.log"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(logBody)), "\n")
	uvInstallIdx := -1
	pipxUninstallIdx := -1
	for i, line := range lines {
		if strings.HasPrefix(line, "uv tool install --force --reinstall --python 3.12 --python-preference only-managed ") {
			uvInstallIdx = i
		}
		if line == "pipx uninstall delegated" {
			pipxUninstallIdx = i
		}
	}
	if uvInstallIdx == -1 || pipxUninstallIdx == -1 || uvInstallIdx >= pipxUninstallIdx {
		t.Fatalf("expected uv tool install before pipx uninstall, log:\n%s", logBody)
	}
	target, err := os.Readlink(filepath.Join(bin, "delegated"))
	if err != nil {
		t.Fatalf("expected delegated symlink to remain after pipx uninstall: %v", err)
	}
	if target != filepath.Join(home, "fake-uv-venv", "delegated") {
		t.Fatalf("delegated symlink = %q, want uv venv target", target)
	}
	if _, err := os.Stat(filepath.Join(home, "fake-pipx-venv", "delegated")); !os.IsNotExist(err) {
		t.Fatalf("expected old pipx venv binary removed, stat err: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Skills["delegated"].Tools; len(got) != 1 || got[0].Manager != "uv" || got[0].Python != "3.12" {
		t.Fatalf("unexpected migrated tool state: %+v", got)
	}
}

func TestUpgrade_DelegatedUvFailurePreservesPriorPipxInstall(t *testing.T) {
	home := withFakeHome(t)
	bin := withFakeManagers(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")

	pipxReg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "pipx",
				Package:     "delegated",
				InstallFrom: "checkout",
			}},
		},
	}}
	if err := One("delegated", pipxReg, Options{Target: "codex"}); err != nil {
		t.Fatalf("initial pipx install: %v", err)
	}

	uvReg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "uv",
				Package:     "delegated",
				InstallFrom: "checkout",
				Python:      "3.12",
			}},
		},
	}}
	t.Setenv("UV_FAKE_FAIL", "1")
	if err := Upgrade("delegated", uvReg, Options{Target: "codex"}); err == nil {
		t.Fatal("expected failed uv upgrade to return error")
	}

	pipxLog, err := os.ReadFile(filepath.Join(home, "pipx.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(pipxLog), "uninstall") {
		t.Fatalf("pipx uninstall should not run when uv install fails:\n%s", pipxLog)
	}
	target, err := os.Readlink(filepath.Join(bin, "delegated"))
	if err != nil || target != filepath.Join(home, "fake-pipx-venv", "delegated") {
		t.Fatalf("prior pipx executable should remain intact, target=%q err=%v", target, err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Skills["delegated"].Tools; len(got) != 1 || got[0].Manager != "pipx" {
		t.Fatalf("prior pipx state should remain intact: %+v", got)
	}
}

func pathWithoutExecutable(executable string) string {
	var kept []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, executable)); err == nil {
			continue
		}
		kept = append(kept, dir)
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

func TestUpgrade_DelegatedPipxToUvDistinctBinDirs(t *testing.T) {
	setupDistinctBins := func(t *testing.T, pathDirs func(mgrBin, pipxBin, uvBin string) []string) (home, pipxBin, uvBin string, pipxReg, uvReg *config.Registry) {
		t.Helper()
		home = withFakeHome(t)
		withNonInteractiveStdin(t)

		mgrBin := filepath.Join(home, "mgr-bin")
		pipxBin = filepath.Join(home, "pipx-bin")
		uvBin = filepath.Join(home, "uv-bin")
		for _, dir := range []string{mgrBin, pipxBin, uvBin} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeFakePipx(t, mgrBin)
		writeFakeUv(t, mgrBin)
		t.Setenv("PIPX_FAKE_BIN", pipxBin)
		t.Setenv("PIPX_FAKE_EXE", "keyframe")
		t.Setenv("UV_FAKE_BIN", uvBin)
		t.Setenv("UV_FAKE_EXE", "keyframe")

		basePath := pathWithoutExecutable("keyframe")
		dirs := append(pathDirs(mgrBin, pipxBin, uvBin), basePath)
		t.Setenv("PATH", strings.Join(dirs, string(os.PathListSeparator)))

		repo := writeDelegatedRepo(t, home, "keyframe", "ok")
		pipxReg = &config.Registry{Delegated: map[string]config.DelegatedRepo{
			"keyframe": {
				Repo: repo,
				Ref:  "main",
				Tools: []config.DelegatedToolSpec{{
					Executable:  "keyframe",
					Manager:     "pipx",
					Package:     "keyframe",
					InstallFrom: "checkout",
				}},
			},
		}}
		uvReg = &config.Registry{Delegated: map[string]config.DelegatedRepo{
			"keyframe": {
				Repo: repo,
				Ref:  "main",
				Tools: []config.DelegatedToolSpec{{
					Executable:  "keyframe",
					Manager:     "uv",
					Package:     "keyframe",
					InstallFrom: "checkout",
					Python:      "3.12",
				}},
			},
		}}
		return home, pipxBin, uvBin, pipxReg, uvReg
	}

	t.Run("uv bin missing from PATH preserves pipx install", func(t *testing.T) {
		home, pipxBin, _, pipxReg, uvReg := setupDistinctBins(t, func(mgrBin, pipxBin, _ string) []string {
			return []string{mgrBin, pipxBin}
		})
		if err := One("keyframe", pipxReg, Options{Target: "codex"}); err != nil {
			t.Fatalf("initial pipx install: %v", err)
		}

		err := Upgrade("keyframe", uvReg, Options{Target: "codex"})
		if err == nil || !strings.Contains(err.Error(), "uv tool update-shell") {
			t.Fatalf("expected uv tool update-shell error, got: %v", err)
		}

		pipxLog, err := os.ReadFile(filepath.Join(home, "pipx.log"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(pipxLog), "uninstall") {
			t.Fatalf("pipx uninstall must not run when uv executable is not on PATH:\n%s", pipxLog)
		}

		target, err := os.Readlink(filepath.Join(pipxBin, "keyframe"))
		if err != nil || target != filepath.Join(home, "fake-pipx-venv", "keyframe") {
			t.Fatalf("pipx-bin/keyframe should remain intact, target=%q err=%v", target, err)
		}

		s, err := state.Load()
		if err != nil {
			t.Fatal(err)
		}
		got := s.Skills["keyframe"].Tools
		if len(got) != 1 || got[0].Manager != "pipx" || got[0].Path != filepath.Join(pipxBin, "keyframe") {
			t.Fatalf("state.json should keep pipx tool record, got: %+v", got)
		}
	})

	t.Run("pipx bin before uv bin records uv path and cleans pipx shim", func(t *testing.T) {
		home, pipxBin, uvBin, pipxReg, uvReg := setupDistinctBins(t, func(mgrBin, pipxBin, uvBin string) []string {
			return []string{mgrBin, pipxBin, uvBin}
		})
		t.Setenv("DELEGATED_TOKEN", "test-token")

		if err := One("keyframe", pipxReg, Options{Target: "codex"}); err != nil {
			t.Fatalf("initial pipx install: %v", err)
		}
		if err := Upgrade("keyframe", uvReg, Options{Target: "codex"}); err != nil {
			t.Fatalf("upgrade pipx -> uv: %v", err)
		}

		wantUvPath := filepath.Join(uvBin, "keyframe")
		s, err := state.Load()
		if err != nil {
			t.Fatal(err)
		}
		got := s.Skills["keyframe"].Tools
		if len(got) != 1 || got[0].Manager != "uv" || got[0].Python != "3.12" || got[0].Path != wantUvPath {
			t.Fatalf("state.json should record %s via uv, got: %+v", wantUvPath, got)
		}

		if _, err := os.Lstat(filepath.Join(pipxBin, "keyframe")); !os.IsNotExist(err) {
			t.Fatalf("expected pipx uninstall to remove pipx-bin/keyframe, lstat err: %v", err)
		}
		target, err := os.Readlink(wantUvPath)
		if err != nil || target != filepath.Join(home, "fake-uv-venv", "keyframe") {
			t.Fatalf("expected uv-bin/keyframe to point to fake-uv-venv, target=%q err=%v", target, err)
		}

		var docOut bytes.Buffer
		if err := Doctor(&docOut, uvReg, Options{Target: "codex"}); err != nil {
			t.Fatalf("doctor after migration failed: %v\n%s", err, docOut.String())
		}
		if !strings.Contains(docOut.String(), "summary: 0 issue(s), 0 warning(s)") {
			t.Fatalf("expected clean doctor summary, got:\n%s", docOut.String())
		}

		var upgradeErr error
		upgradeOut := captureStdout(t, func() {
			upgradeErr = Upgrade("keyframe", uvReg, Options{Target: "codex"})
		})
		if upgradeErr != nil {
			t.Fatalf("second upgrade failed: %v", upgradeErr)
		}
		if !strings.Contains(upgradeOut, "already up to date") {
			t.Fatalf("expected second upgrade to report already up to date, got: %q", upgradeOut)
		}
	})

	t.Run("pipx uninstall failure leaves shadowing shim and preserves pipx state", func(t *testing.T) {
		_, pipxBin, uvBin, pipxReg, uvReg := setupDistinctBins(t, func(mgrBin, pipxBin, uvBin string) []string {
			return []string{mgrBin, pipxBin, uvBin}
		})

		if err := One("keyframe", pipxReg, Options{Target: "codex"}); err != nil {
			t.Fatalf("initial pipx install: %v", err)
		}

		t.Setenv("PIPX_FAKE_UNINSTALL_FAIL", "1")
		pipxPath := filepath.Join(pipxBin, "keyframe")
		uvPath := filepath.Join(uvBin, "keyframe")

		for attempt := 1; attempt <= 2; attempt++ {
			err := Upgrade("keyframe", uvReg, Options{Target: "codex"})
			if err == nil {
				t.Fatalf("attempt %d: expected shadowing error when pipx uninstall fails", attempt)
			}
			if !strings.Contains(err.Error(), pipxPath) || !strings.Contains(err.Error(), uvPath) {
				t.Fatalf("attempt %d: error should name both %q and %q, got: %v", attempt, pipxPath, uvPath, err)
			}

			s, err := state.Load()
			if err != nil {
				t.Fatal(err)
			}
			got := s.Skills["keyframe"].Tools
			if len(got) != 1 || got[0].Manager != "pipx" || got[0].Path != pipxPath {
				t.Fatalf("attempt %d: state.json should preserve pipx tool record at %s, got: %+v", attempt, pipxPath, got)
			}
		}
	})
}

func TestUpgrade_DelegatedRemovesUnmodifiedObsoleteFileAndPreservesModified(t *testing.T) {
	home := withFakeHome(t)
	withNonInteractiveStdin(t)

	repo := filepath.Join(home, "delegated-obsolete-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	v1Script := `#!/bin/sh
set -eu
op=install
target=all
install_root="$HOME"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --plan) op=plan ;;
    --install) op=install ;;
    --uninstall) op=uninstall ;;
    --target) shift; target="$1" ;;
    --install-root) shift; install_root="$1" ;;
    --json) ;;
  esac
  shift
done
dir="$install_root/.codex/skills/delegated"
f1="$dir/SKILL.md"
f2="$dir/obsolete-clean.md"
f3="$dir/obsolete-dirty.md"
if [ "$op" = "install" ]; then
  mkdir -p "$dir"
  printf '# v1 skill\n' > "$f1"
  printf '# obsolete clean\n' > "$f2"
  printf '# obsolete dirty\n' > "$f3"
fi
if [ "$op" = "install" ]; then
  s1=$(shasum -a 256 "$f1" | awk '{print $1}')
  s2=$(shasum -a 256 "$f2" | awk '{print $1}')
  s3=$(shasum -a 256 "$f3" | awk '{print $1}')
  printf '{"schema":1,"name":"delegated","version":"0.2.0","operation":"%s","kind":"delegated","targets":{"codex":{"files":[{"path":"%s","sha256":"%s"},{"path":"%s","sha256":"%s"},{"path":"%s","sha256":"%s"}]}},"warnings":[]}\n' "$op" "$f1" "$s1" "$f2" "$s2" "$f3" "$s3"
else
  printf '{"schema":1,"name":"delegated","version":"0.2.0","operation":"%s","kind":"delegated","targets":{"codex":{"files":[{"path":"%s"},{"path":"%s"},{"path":"%s"}]}},"warnings":[]}\n' "$op" "$f1" "$f2" "$f3"
fi
`
	scriptPath := filepath.Join(repo, "install-skill.sh")
	if err := os.WriteFile(scriptPath, []byte(v1Script), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "init", "-b", "main")
	run(t, repo, "git", "config", "user.email", "test@example.com")
	run(t, repo, "git", "config", "user.name", "Test")
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "v1")

	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install v1: %v", err)
	}

	skillDir := filepath.Join(home, ".codex", "skills", "delegated")
	cleanObsolete := filepath.Join(skillDir, "obsolete-clean.md")
	dirtyObsolete := filepath.Join(skillDir, "obsolete-dirty.md")
	if err := os.WriteFile(dirtyObsolete, []byte("local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	v2Script := `#!/bin/sh
set -eu
op=install
target=all
install_root="$HOME"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --plan) op=plan ;;
    --install) op=install ;;
    --uninstall) op=uninstall ;;
    --target) shift; target="$1" ;;
    --install-root) shift; install_root="$1" ;;
    --json) ;;
  esac
  shift
done
dir="$install_root/.codex/skills/delegated"
f1="$dir/SKILL.md"
if [ "$op" = "install" ]; then
  mkdir -p "$dir"
  printf '# v2 skill\n' > "$f1"
  s1=$(shasum -a 256 "$f1" | awk '{print $1}')
  printf '{"schema":1,"name":"delegated","version":"0.3.0","operation":"%s","kind":"delegated","targets":{"codex":{"files":[{"path":"%s","sha256":"%s"}]}},"warnings":[]}\n' "$op" "$f1" "$s1"
else
  printf '{"schema":1,"name":"delegated","version":"0.3.0","operation":"%s","kind":"delegated","targets":{"codex":{"files":[{"path":"%s"}]}},"warnings":[]}\n' "$op" "$f1"
fi
`
	if err := os.WriteFile(scriptPath, []byte(v2Script), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "v2")

	var upgradeErr error
	errOut := captureStderr(t, func() {
		upgradeErr = Upgrade("delegated", reg, Options{Target: "codex"})
	})
	if upgradeErr != nil {
		t.Fatalf("upgrade to v2: %v", upgradeErr)
	}
	if _, err := os.Stat(cleanObsolete); !os.IsNotExist(err) {
		t.Fatalf("unmodified obsolete file should be removed, stat err: %v", err)
	}
	dirtyBody, err := os.ReadFile(dirtyObsolete)
	if err != nil {
		t.Fatalf("locally modified obsolete file should be preserved: %v", err)
	}
	if string(dirtyBody) != "local edit\n" {
		t.Fatalf("locally modified obsolete file content = %q, want %q", string(dirtyBody), "local edit\n")
	}
	if !strings.Contains(errOut, "warn: leaving locally-modified") || !strings.Contains(errOut, "obsolete-dirty.md") {
		t.Fatalf("expected warning for locally modified obsolete file, stderr:\n%s", errOut)
	}
	skillBody, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	if err != nil || string(skillBody) != "# v2 skill\n" {
		t.Fatalf("SKILL.md = %q err=%v, want v2 content", string(skillBody), err)
	}
}

func TestUpgrade_DelegatedModifiedOwnedFileFailsBeforeUvToolInstall(t *testing.T) {
	home := withFakeHome(t)
	withNonInteractiveStdin(t)
	withFakeManagers(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")

	pipxReg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "pipx",
				Package:     "delegated",
				InstallFrom: "checkout",
			}},
		},
	}}
	if err := One("delegated", pipxReg, Options{Target: "codex"}); err != nil {
		t.Fatalf("initial pipx install: %v", err)
	}

	skillPath := filepath.Join(home, ".codex", "skills", "delegated", "SKILL.md")
	if err := os.WriteFile(skillPath, []byte("local user edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	uvReg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable:  "delegated",
				Manager:     "uv",
				Package:     "delegated",
				InstallFrom: "checkout",
				Python:      "3.12",
			}},
		},
	}}
	err := Upgrade("delegated", uvReg, Options{Target: "codex"})
	if err == nil {
		t.Fatal("expected non-interactive upgrade with locally modified owned file to fail")
	}
	if !strings.Contains(err.Error(), "existing file differs") || strings.Contains(err.Error(), "unmanaged") {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(home, "uv.log")); !os.IsNotExist(statErr) {
		t.Fatalf("uv tool install must not run when ownership planning fails, stat err: %v", statErr)
	}
	body, err := os.ReadFile(skillPath)
	if err != nil || string(body) != "local user edit\n" {
		t.Fatalf("locally modified file should remain untouched, body=%q err=%v", string(body), err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Skills["delegated"].Tools; len(got) != 1 || got[0].Manager != "pipx" {
		t.Fatalf("prior pipx state should remain intact, got: %+v", got)
	}
}

func TestUninstall_DelegatedUvToolCallsUvToolUninstall(t *testing.T) {
	home := withFakeHome(t)
	bin := withFakeUv(t, home, "delegated")
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {
			Repo: repo,
			Ref:  "main",
			Tools: []config.DelegatedToolSpec{{
				Executable: "delegated",
				Manager:    "uv",
				Package:    "delegated",
			}},
		},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	if err := Uninstall("delegated"); err != nil {
		t.Fatalf("uninstall delegated: %v", err)
	}
	logBody, err := os.ReadFile(filepath.Join(home, "uv.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(logBody), "--python") {
		t.Fatalf("uv install without python spec should omit --python, got:\n%s", logBody)
	}
	if !strings.Contains(string(logBody), "tool uninstall delegated") {
		t.Fatalf("expected uv tool uninstall, got:\n%s", logBody)
	}
	if _, err := os.Stat(filepath.Join(bin, "delegated")); !os.IsNotExist(err) {
		t.Fatalf("expected delegated executable removed, stat err: %v", err)
	}
}

func TestDoctor_DelegatedToolChecksMissingManagerAndDrift(t *testing.T) {
	t.Run("missing uv manager", func(t *testing.T) {
		home := withFakeHome(t)
		repo := writeDelegatedRepo(t, home, "keyframe", "ok")
		gitPath, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(home, "git-only-bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)

		reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
			"keyframe": {
				Repo: repo,
				Ref:  "main",
				Tools: []config.DelegatedToolSpec{{
					Executable:  "keyframe",
					Manager:     "uv",
					Package:     "keyframe",
					InstallFrom: "checkout",
					Python:      "3.12",
				}},
			},
		}}
		var out bytes.Buffer
		err = Doctor(&out, reg, Options{Target: "tools"})
		if err == nil {
			t.Fatalf("expected doctor error when uv is missing:\n%s", out.String())
		}
		text := out.String()
		if !strings.Contains(text, "uv not found; install with: brew install uv") {
			t.Fatalf("expected uv missing remediation in doctor output:\n%s", text)
		}
		if strings.Contains(text, "uv tool install keyframe") {
			t.Fatalf("doctor must not emit raw uv tool install keyframe:\n%s", text)
		}
	})

	t.Run("manager and python drift", func(t *testing.T) {
		home := withFakeHome(t)
		withFakeManagers(t, home, "delegated")
		repo := writeDelegatedRepo(t, home, "delegated", "ok")

		pipxReg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
			"delegated": {
				Repo: repo,
				Ref:  "main",
				Tools: []config.DelegatedToolSpec{{
					Executable:  "delegated",
					Manager:     "pipx",
					Package:     "delegated",
					InstallFrom: "checkout",
				}},
			},
		}}
		if err := One("delegated", pipxReg, Options{Target: "codex"}); err != nil {
			t.Fatalf("install delegated: %v", err)
		}

		uvReg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
			"delegated": {
				Repo: repo,
				Ref:  "main",
				Tools: []config.DelegatedToolSpec{{
					Executable:  "delegated",
					Manager:     "uv",
					Package:     "delegated",
					InstallFrom: "checkout",
					Python:      "3.12",
				}},
			},
		}}
		var out bytes.Buffer
		err := Doctor(&out, uvReg, Options{Target: "codex"})
		if err == nil {
			t.Fatalf("expected doctor drift error:\n%s", out.String())
		}
		text := out.String()
		for _, want := range []string{
			"manager drift",
			"python drift",
			"mise-en-place upgrade delegated",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("doctor output missing %q:\n%s", want, text)
			}
		}
	})
}

func TestSetup_DelegatedSetupContract(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	outcome := EvaluateSetup(reg, Options{Target: "codex"}, SetupOptions{
		Skill:      "delegated",
		Capability: config.CapabilityQuery,
	})
	if outcome.Kind != SetupIncomplete {
		t.Fatalf("kind = %s, want %s: %+v", outcome.Kind, SetupIncomplete, outcome)
	}
	if len(outcome.Results) != 1 || outcome.Results[0].Key != "env:DELEGATED_TOKEN" {
		t.Fatalf("unexpected results: %+v", outcome.Results)
	}
}

func TestInstall_DelegatedLatestReleaseRecordsResolvedRef(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	run(t, repo, "git", "tag", "v0.2.0")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Channel: "latest-release", FallbackRef: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if sk.Ref != "v0.2.0" || sk.Commit == "" || sk.Channel != "latest-release" || sk.FallbackRef != "main" || sk.ConfiguredRef != "" {
		t.Fatalf("bad delegated channel state: %+v", sk)
	}
}

func TestInstall_DelegatedLatestReleaseUsesFallbackWithoutTags(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Channel: "latest-release", FallbackRef: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if sk.Ref != "main" || sk.Commit == "" || sk.Channel != "latest-release" || sk.FallbackRef != "main" {
		t.Fatalf("bad fallback delegated state: %+v", sk)
	}
}

func TestInstall_DelegatedLatestReleaseRequiresTagOrFallback(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Channel: "latest-release"},
	}}
	err := One("delegated", reg, Options{Target: "codex"})
	if err == nil || !strings.Contains(err.Error(), "no stable release tags") {
		t.Fatalf("expected missing tag/fallback error, got %v", err)
	}
}

func TestInstall_LatestStableReleaseTagSortsSemver(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	for _, tag := range []string{"v0.9.0", "v0.10.0", "v0.10.0-beta.1", "not-a-version", "v0.2.5"} {
		run(t, repo, "git", "tag", tag)
	}
	got, err := latestStableReleaseTag(repo)
	if err != nil {
		t.Fatalf("latestStableReleaseTag: %v", err)
	}
	if got != "v0.10.0" {
		t.Fatalf("latest tag = %q, want v0.10.0", got)
	}
}

func TestInstall_DelegatedBadJSONAndNameMismatchFail(t *testing.T) {
	home := withFakeHome(t)
	badJSON := writeDelegatedRepo(t, home, "badjson", "bad-json")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"badjson": {Repo: badJSON, Ref: "main"},
	}}
	if err := One("badjson", reg, Options{Target: "codex"}); err == nil || !strings.Contains(err.Error(), "not JSON") {
		t.Fatalf("expected JSON error, got %v", err)
	}

	wrongName := writeDelegatedRepo(t, home, "wrongname", "wrong-name")
	reg = &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"wrongname": {Repo: wrongName, Ref: "main"},
	}}
	if err := One("wrongname", reg, Options{Target: "codex"}); err == nil || !strings.Contains(err.Error(), "name mismatch") {
		t.Fatalf("expected name mismatch, got %v", err)
	}
}

func TestInstall_DelegatedCollisionBlocksBeforeMutation(t *testing.T) {
	home := withFakeHome(t)
	withNonInteractiveStdin(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	file := filepath.Join(home, ".codex", "skills", "delegated", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("handmade\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	err := One("delegated", reg, Options{Target: "codex"})
	if err == nil || !strings.Contains(err.Error(), "unmanaged") {
		t.Fatalf("expected unmanaged collision, got %v", err)
	}
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "handmade\n" {
		t.Fatalf("installer mutated file before collision check: %q", string(body))
	}
}

func TestInstall_DelegatedRejectsStagedPathOutsideInstallRoot(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "outside-root")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	err := One("delegated", reg, Options{Target: "codex"})
	if err == nil || !strings.Contains(err.Error(), "escapes --install-root") {
		t.Fatalf("expected staged path validation failure, got %v", err)
	}
}

func TestInstall_DelegatedUninstallRemovesStateAndFiles(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	if err := Uninstall("delegated"); err != nil {
		t.Fatalf("uninstall delegated: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "skills", "delegated", "SKILL.md")); err == nil {
		t.Fatal("delegated file should be removed")
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Skills["delegated"]; ok {
		t.Fatal("delegated state should be removed")
	}
}

func TestInstall_DelegatedUpgradeUpdatesState(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}

	scriptPath := filepath.Join(repo, "install-skill.sh")
	body, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	body = []byte(strings.ReplaceAll(string(body), `"version":"0.2.0"`, `"version":"0.3.0"`))
	if err := os.WriteFile(scriptPath, body, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "upgrade")

	if err := Upgrade("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("upgrade delegated: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Skills["delegated"].Version; got != "0.3.0" {
		t.Fatalf("expected upgraded version, got %s", got)
	}
}

func TestInstall_DelegatedUpgradeSkipsWhenCurrent(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	run(t, repo, "git", "tag", "v0.2.0")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Channel: "latest-release"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	if err := Upgrade("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("upgrade delegated: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Skills["delegated"].Version; got != "0.2.0" {
		t.Fatalf("expected current version to remain, got %s", got)
	}
}

func TestInstall_DelegatedUpgradeLatestReleaseUpdatesState(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "ok")
	run(t, repo, "git", "tag", "v0.2.0")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Channel: "latest-release"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}

	scriptPath := filepath.Join(repo, "install-skill.sh")
	body, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	body = []byte(strings.ReplaceAll(string(body), `"version":"0.2.0"`, `"version":"0.3.0"`))
	if err := os.WriteFile(scriptPath, body, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "git", "add", ".")
	run(t, repo, "git", "commit", "-m", "upgrade")
	run(t, repo, "git", "tag", "v0.3.0")

	if err := Upgrade("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("upgrade delegated: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	sk := s.Skills["delegated"]
	if sk.Version != "0.3.0" || sk.Ref != "v0.3.0" || sk.Commit == "" || sk.Channel != "latest-release" {
		t.Fatalf("expected upgraded latest state, got %+v", sk)
	}
}

func TestInstall_DelegatedPreservesExecutableMode(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "delegated", "executable-file")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"delegated": {Repo: repo, Ref: "main"},
	}}
	if err := One("delegated", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install delegated: %v", err)
	}
	path := filepath.Join(home, ".codex", "skills", "delegated", "SKILL.md")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat installed file: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable mode to be preserved, got %v", info.Mode().Perm())
	}
}
