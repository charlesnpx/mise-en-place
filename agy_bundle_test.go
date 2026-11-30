package miseenplace

import (
	"io/fs"
	"path"
	"path/filepath"
	"testing"

	"github.com/charlesnpx/mise-en-place/internal/config"
	"github.com/charlesnpx/mise-en-place/internal/install"
)

func TestBundledManagedSkillsShipValidAgyPayloads(t *testing.T) {
	reg, err := config.LoadRegistry(filepath.Join(".", "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range reg.Managed {
		manifest, err := config.LoadSkillManifest(filepath.Join("skills", name, "skill.yaml"))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		target, ok := manifest.Targets[config.AgyTarget]
		if !ok {
			t.Errorf("%s: skill.yaml declares no agy target", name)
			continue
		}
		payload := path.Join("skills", name, target.Payload)
		found := 0
		err = fs.WalkDir(Bundled, payload, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || d.Name() != "SKILL.md" {
				return nil
			}
			found++
			b, err := Bundled.ReadFile(p)
			if err != nil {
				return err
			}
			dir := path.Base(path.Dir(p))
			if path.Dir(p) == payload {
				dir = path.Base(target.InstallTo)
			}
			if err := install.ValidateAgySkillFile(b, dir); err != nil {
				t.Errorf("%s: %v", p, err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("%s: walk %s: %v", name, payload, err)
		}
		if found == 0 {
			t.Errorf("%s: agy payload %s has no SKILL.md", name, payload)
		}
	}
}
