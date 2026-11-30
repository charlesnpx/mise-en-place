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

func TestInstall_SecondTargetKeepsFirstTargetState(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeTriTargetFixture(t, skillsRoot, "fixture", "---\nname: fixture\ndescription: agy\n---\n")
	reg := &config.Registry{Managed: []string{"fixture"}}

	if err := One("fixture", reg, agyOpts(skillsRoot, "codex")); err != nil {
		t.Fatalf("install codex: %v", err)
	}
	if err := One("fixture", reg, agyOpts(skillsRoot, "agy")); err != nil {
		t.Fatalf("install agy: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	targets := s.Skills["fixture"].Targets
	if _, ok := targets["codex"]; !ok {
		t.Fatalf("codex target record dropped: %+v", targets)
	}
	if _, ok := targets["agy"]; !ok {
		t.Fatalf("agy target record missing: %+v", targets)
	}
	if err := Uninstall("fixture"); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	for _, dir := range []string{hostpaths.CodexSkillsDir(), hostpaths.AgySkillsDir()} {
		if _, err := os.Stat(filepath.Join(dir, "fixture")); err == nil {
			t.Errorf("uninstall left %s/fixture behind", dir)
		}
	}
}

func TestValidateAgySkillFile_ClosingFenceAtEOF(t *testing.T) {
	if err := ValidateAgySkillFile([]byte("---\nname: x\ndescription: y\n---"), "x"); err != nil {
		t.Fatalf("closing --- at EOF: %v", err)
	}
}

func TestAgyInstalledFindings_NestedSkillHasNoEntryPoint(t *testing.T) {
	withFakeHome(t)
	nested := filepath.Join(hostpaths.AgySkillsDir(), "group", "fixture", "SKILL.md")
	sk := state.Skill{Targets: map[string]state.TargetRecord{
		config.AgyTarget: {Files: []state.FileRecord{{Path: nested}}},
	}}
	findings := agyInstalledFindings(sk)
	if len(findings) != 1 || !strings.Contains(findings[0], "cannot discover") {
		t.Fatalf("findings = %v", findings)
	}
}

func TestVisibleInventory_MatchesAgyHyphenName(t *testing.T) {
	v := visibleSkillInventory{}
	v.add("relay-steer", visibleHostAgy)
	v.add("relay:steer", visibleHostCodex)
	got := v.match([]string{"relay:steer"})
	if len(got.Names) != 1 || got.Names[0] != "relay:steer" {
		t.Fatalf("names = %v", got.Names)
	}
	if !got.Hosts[visibleHostAgy] || !got.Hosts[visibleHostCodex] {
		t.Fatalf("hosts = %v", got.Hosts)
	}
}

func TestInstallAll_AgyTargetSkipsDelegatedWithoutAgy(t *testing.T) {
	home := withFakeHome(t)
	skillsRoot := filepath.Join(home, "skills")
	writeTriTargetFixture(t, skillsRoot, "fixture", "---\nname: fixture\ndescription: agy\n---\n")
	repo := writeDelegatedRepo(t, home, "remote", "ok")
	reg := &config.Registry{
		Managed:   []string{"fixture"},
		Delegated: map[string]config.DelegatedRepo{"remote": {Repo: repo, Ref: "main"}},
	}
	var err error
	stderr := captureStderr(t, func() {
		err = All(reg, agyOpts(skillsRoot, "agy"))
	})
	if err != nil {
		t.Fatalf("install --all --target agy: %v", err)
	}
	if !strings.Contains(stderr, "delegated remote: "+errDelegatedNoAgyTarget) {
		t.Fatalf("missing delegated skip warning: %q", stderr)
	}
	logBody, _ := os.ReadFile(filepath.Join(home, "installer.log"))
	if got := string(logBody); got != "plan:all\n" {
		t.Fatalf("installer calls = %q, want only the agy probe", got)
	}
}

func TestInstall_DelegatedAgyTargetInstallsAndKeepsCodexRecord(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "remote", "agy")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{"remote": {Repo: repo, Ref: "main"}}}

	if err := One("remote", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install codex: %v", err)
	}
	if err := One("remote", reg, Options{Target: "agy"}); err != nil {
		t.Fatalf("install agy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hostpaths.AgySkillsDir(), "remote", "SKILL.md")); err != nil {
		t.Fatalf("agy skill missing: %v", err)
	}
	s, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	targets := s.Skills["remote"].Targets
	if _, ok := targets["codex"]; !ok {
		t.Fatalf("codex record dropped: %+v", targets)
	}
	if _, ok := targets["agy"]; !ok {
		t.Fatalf("agy record missing: %+v", targets)
	}
}

func TestUpgrade_DelegatedTargetFromOlderCommitIsNotUpToDate(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "remote", "agy")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{"remote": {Repo: repo, Ref: "main"}}}
	if err := One("remote", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install codex: %v", err)
	}
	run(t, repo, "git", "commit", "--allow-empty", "-m", "advance")
	if err := One("remote", reg, Options{Target: "agy"}); err != nil {
		t.Fatalf("install agy: %v", err)
	}
	var err error
	stdout := captureStdout(t, func() {
		err = Upgrade("remote", reg, Options{Target: "all"})
	})
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if strings.Contains(stdout, "already up to date") {
		t.Fatalf("upgrade treated codex target from older commit as current: %q", stdout)
	}
}

func TestInstallAll_AgyTargetInstallsPrivateOptionalDelegatedAlreadyInstalled(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "remote", "agy")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{
		"remote": {Repo: repo, Ref: "main", Visibility: "private", Optional: true},
	}}
	if err := One("remote", reg, Options{Target: "codex"}); err != nil {
		t.Fatalf("install codex: %v", err)
	}
	if err := All(reg, agyOpts("", "agy")); err != nil {
		t.Fatalf("install --all --target agy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hostpaths.AgySkillsDir(), "remote", "SKILL.md")); err != nil {
		t.Fatalf("installed private delegated skill was skipped for agy: %v", err)
	}
}

func TestInstall_AgyTargetDoesNotUninstallRenamedDelegatedWithoutAgy(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "remote", "ok")
	s := state.Empty()
	s.Skills["old-remote"] = state.Skill{Kind: "delegated", Repo: repo}
	if err := state.Save(s); err != nil {
		t.Fatal(err)
	}
	reg := &config.Registry{
		Delegated: map[string]config.DelegatedRepo{"remote": {Repo: repo, Ref: "main"}},
		Renames:   map[string]string{"old-remote": "remote"},
	}
	err := One("remote", reg, agyOpts("", "agy"))
	if err == nil || !strings.Contains(err.Error(), errDelegatedNoAgyTarget) {
		t.Fatalf("err = %v, want agy delegated error", err)
	}
	after, err := state.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := after.Skills["old-remote"]; !ok {
		t.Fatalf("renamed delegated skill was uninstalled under --target agy")
	}
}

func TestSetup_AgyTargetSkipsDelegatedWithoutAgy(t *testing.T) {
	home := withFakeHome(t)
	repo := writeDelegatedRepo(t, home, "remote", "ok")
	reg := &config.Registry{Delegated: map[string]config.DelegatedRepo{"remote": {Repo: repo, Ref: "main"}}}
	outcome := EvaluateSetup(reg, agyOpts("", "agy"), SetupOptions{})
	for _, msg := range outcome.Errors {
		t.Errorf("unexpected setup error: %s", msg)
	}
	outcome = EvaluateSetup(reg, agyOpts("", "agy"), SetupOptions{Skill: "remote"})
	found := false
	for _, msg := range outcome.Errors {
		if strings.Contains(msg, errDelegatedNoAgyTarget) {
			found = true
		}
	}
	if !found {
		t.Fatalf("explicit delegated setup under agy should error: %+v", outcome)
	}
}
