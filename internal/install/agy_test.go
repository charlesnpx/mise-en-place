package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charlesnpx/mise-en-place/internal/config"
	"github.com/charlesnpx/mise-en-place/internal/hostpaths"
	"github.com/charlesnpx/mise-en-place/internal/state"
)

func writeTriTargetFixture(t *testing.T, root, name, agySkillMD string) (skillDir string) {
	t.Helper()
	skillDir = filepath.Join(root, name)
	for target, body := range map[string]string{
		"claude": "---\nname: " + name + "\ndescription: claude\n---\n",
		"codex":  "---\nname: " + name + "\ndescription: codex\n---\n",
		"agy":    agySkillMD,
	} {
		dir := filepath.Join(skillDir, target)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	manifest := "name: " + name + `
version: 0.1.0
manifest_schema: 1
min_installer: "0.5.0"
targets:
  claude:
    type: skill_dir
    payload: claude
    install_to: ~/.claude/skills/` + name + `
  codex:
    type: skill_dir
    payload: codex
    install_to: ~/.codex/skills/` + name + `
  agy:
    type: skill_dir
    payload: agy
    install_to: ~/.gemini/config/skills/` + name + `
`
	if err := os.WriteFile(filepath.Join(skillDir, "skill.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return skillDir
}

func agyOpts(skillsRoot, target string) Options {
	return Options{Target: target, RunningInstaller: "0.5.0", ManifestSchema: 1, SkillsRoot: skillsRoot}
}

func TestInstall_AgyTargetOnly(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeTriTargetFixture(t, skillsRoot, "fixture", "---\nname: fixture\ndescription: agy\n---\n")
	reg := &config.Registry{Managed: []string{"fixture"}}

	if err := One("fixture", reg, agyOpts(skillsRoot, "agy")); err != nil {
		t.Fatalf("install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hostpaths.AgySkillsDir(), "fixture", "SKILL.md")); err != nil {
		t.Fatalf("agy payload missing: %v", err)
	}
	for _, other := range []string{hostpaths.ClaudeSkillsDir(), hostpaths.CodexSkillsDir()} {
		if _, err := os.Stat(filepath.Join(other, "fixture")); err == nil {
			t.Errorf("--target agy should not install into %s", other)
		}
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Skills["fixture"].Targets; len(got) != 1 || len(got["agy"].Files) != 1 {
		t.Fatalf("state targets: %+v", got)
	}
}

func TestInstall_AllIncludesAgy(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeTriTargetFixture(t, skillsRoot, "fixture", "---\nname: fixture\ndescription: agy\n---\n")
	reg := &config.Registry{Managed: []string{"fixture"}}

	if err := One("fixture", reg, agyOpts(skillsRoot, "all")); err != nil {
		t.Fatalf("install: %v", err)
	}
	for _, root := range []string{hostpaths.ClaudeSkillsDir(), hostpaths.CodexSkillsDir(), hostpaths.AgySkillsDir()} {
		if _, err := os.Stat(filepath.Join(root, "fixture", "SKILL.md")); err != nil {
			t.Errorf("payload missing under %s: %v", root, err)
		}
	}
	if err := Uninstall("fixture"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hostpaths.AgySkillsDir(), "fixture")); err == nil {
		t.Errorf("uninstall should prune the empty agy skill directory")
	}
}

func TestInstallAll_AgyTargetSkipsDelegated(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeTriTargetFixture(t, skillsRoot, "fixture", "---\nname: fixture\ndescription: agy\n---\n")
	reg := &config.Registry{
		Managed:   []string{"fixture"},
		Delegated: map[string]config.DelegatedRepo{"remote": {Repo: "github.com/example/does-not-exist", Ref: "main"}},
	}
	var err error
	stderr := captureStderr(t, func() {
		err = All(reg, agyOpts(skillsRoot, "agy"))
	})
	if err != nil {
		t.Fatalf("install --all --target agy: %v", err)
	}
	if !strings.Contains(stderr, "delegated remote: delegated installers do not provide an agy target") {
		t.Fatalf("missing delegated skip warning: %q", stderr)
	}
}

func TestValidateAgySkillFile(t *testing.T) {
	cases := []struct {
		name, content, dir, want string
	}{
		{"valid", "---\nname: pr-review\ndescription: Review PRs.\n---\nbody\n", "pr-review", ""},
		{"colon", "---\nname: \"pr:review\"\ndescription: x\n---\n", "pr-review", "lowercase and hyphenated"},
		{"mismatch", "---\nname: pr-review\ndescription: x\n---\n", "other", "does not match directory"},
		{"extra", "---\nname: x\ndescription: x\nargument-hint: \"[n]\"\n---\n", "x", "unsupported keys [argument-hint]"},
		{"nodesc", "---\nname: x\n---\n", "x", "description is required"},
		{"nofm", "# x\n", "x", "missing YAML frontmatter"},
	}
	for _, tc := range cases {
		err := ValidateAgySkillFile([]byte(tc.content), tc.dir)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: unexpected %v", tc.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestDoctor_ReportsInvalidInstalledAgyFrontmatter(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeTriTargetFixture(t, skillsRoot, "fixture", "---\nname: fixture\ndescription: agy\ndisable-model-invocation: true\n---\n")
	reg := &config.Registry{Managed: []string{"fixture"}}
	if err := One("fixture", reg, agyOpts(skillsRoot, "agy")); err != nil {
		t.Fatalf("install: %v", err)
	}
	var out bytes.Buffer
	err := Doctor(&out, reg, agyOpts(skillsRoot, "all"))
	if err == nil {
		t.Fatalf("doctor should fail; output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "unsupported keys [disable-model-invocation]") {
		t.Fatalf("doctor output missing agy finding:\n%s", out.String())
	}
}

func TestInventoryVisibleSkills_IncludesAgy(t *testing.T) {
	home := withFakeHome(t)
	writeVisibleSkill(t, filepath.Join(home, ".gemini", "config", "skills"), "witness")
	visible, err := inventoryVisibleSkills()
	if err != nil {
		t.Fatal(err)
	}
	if !visible["witness"][visibleHostAgy] {
		t.Fatalf("agy skill missing from inventory: %+v", visible)
	}
}
