package miseenplace

import (
	"io/fs"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/charlesnpx/mise-en-place/internal/config"
	"github.com/charlesnpx/mise-en-place/internal/install"
)

func bundledSkillNames(t *testing.T, payload string) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(Bundled, payload, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		b, err := Bundled.ReadFile(p)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(b), "\n")[1:] {
			if line == "---" {
				break
			}
			if value, ok := strings.CutPrefix(line, "name:"); ok {
				names = append(names, strings.Trim(strings.TrimSpace(value), `"'`))
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", payload, err)
	}
	sort.Strings(names)
	return names
}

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
		rootInstall := path.Clean(target.InstallTo) == path.Clean(config.AgySkillsRoot)
		if codex, ok := manifest.Targets["codex"]; ok {
			var want []string
			for _, n := range bundledSkillNames(t, path.Join("skills", name, codex.Payload)) {
				want = append(want, strings.ReplaceAll(n, ":", "-"))
			}
			sort.Strings(want)
			if got := bundledSkillNames(t, payload); !reflect.DeepEqual(got, want) {
				t.Errorf("%s: agy skill names %v, want hyphenated codex names %v", name, got, want)
			}
		}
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
			if rootInstall {
				if path.Dir(path.Dir(p)) != payload {
					t.Errorf("%s: root-installed agy SKILL.md must be at %s/<name>/SKILL.md", p, payload)
				}
			} else if path.Dir(p) != payload {
				t.Errorf("%s: agy SKILL.md must be at the payload root for install_to %s", p, target.InstallTo)
			} else {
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
