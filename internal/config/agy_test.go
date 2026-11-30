package config

import (
	"strings"
	"testing"
)

func agyManifest(installTo string) *SkillManifest {
	return &SkillManifest{
		Name:           "fixture",
		Version:        "0.1.0",
		ManifestSchema: 1,
		MinInstaller:   "0.5.0",
		Targets: map[string]*Target{
			AgyTarget: {Type: TargetSkillDir, Payload: "agy", InstallTo: installTo},
		},
	}
}

func TestValidate_AgyInstallTo(t *testing.T) {
	for _, ok := range []string{
		"~/.gemini/config/skills",
		"~/.gemini/config/skills/",
		"~/.gemini/config/skills/humanizer",
		"~/.gemini/config/skills/pr-review-no-file",
	} {
		if err := agyManifest(ok).Validate(); err != nil {
			t.Errorf("install_to %q: unexpected error %v", ok, err)
		}
	}
	for bad, want := range map[string]string{
		"~/.codex/skills/humanizer":            "must be under",
		"~/.gemini/config/skillsx/humanizer":   "must be under",
		"~/.gemini/config/skills/pr:review":    "lowercase-hyphen",
		"~/.gemini/config/skills/Humanizer":    "lowercase-hyphen",
		"~/.gemini/config/skills/a/b":          "lowercase-hyphen",
		"~/.gemini/config/skills/pr__colon__x": "lowercase-hyphen",
	} {
		err := agyManifest(bad).Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("install_to %q: got %v, want error containing %q", bad, err, want)
		}
	}
}

func TestValidate_AgyRequiresSkillDir(t *testing.T) {
	m := agyManifest("~/.gemini/config/skills/fixture")
	m.Targets[AgyTarget].Type = TargetCommand
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "type must be skill_dir") {
		t.Fatalf("got %v", err)
	}
}
