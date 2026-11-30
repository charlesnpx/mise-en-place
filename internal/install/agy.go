package install

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charlesnpx/mise-en-place/internal/config"
	"github.com/charlesnpx/mise-en-place/internal/hostpaths"
	"github.com/charlesnpx/mise-en-place/internal/state"
	"gopkg.in/yaml.v3"
)

const errDelegatedNoAgyTarget = "delegated installer does not provide an agy target"

// delegatedProvidesAgy reports whether the delegated repo's installer plans an
// agy target. Installers that predate agy reject --target agy, so the probe
// plans --target all, which every installer accepts.
func delegatedProvidesAgy(name, installer string) (bool, error) {
	planned, err := runDelegatedInstaller(installer, name, "plan", "all", false, "")
	if err != nil {
		return false, err
	}
	_, ok := planned.Targets[config.AgyTarget]
	return ok, nil
}

var errNoDelegatedAgy = errors.New(errDelegatedNoAgyTarget)

// checkDelegatedAgy prepares the delegated checkout when opts targets agy and
// returns errNoDelegatedAgy if its installer has no agy target. The returned
// checkout is reused for the install so both steps see the same commit. For
// other targets it returns nil and does no work.
func checkDelegatedAgy(name string, repo config.DelegatedRepo, opts Options) (*delegatedCheckout, error) {
	if opts.Target != config.AgyTarget {
		return nil, nil
	}
	checkout, err := prepareDelegatedCheckout(name, repo)
	if err != nil {
		return nil, err
	}
	installer, err := delegatedInstaller(checkout.Dir)
	if err != nil {
		return nil, err
	}
	ok, err := delegatedProvidesAgy(name, installer)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("delegated %s: %w", name, errNoDelegatedAgy)
	}
	return &checkout, nil
}

// agyDiskName is the on-disk agy spelling of a registry skill name.
func agyDiskName(name string) string {
	return strings.ReplaceAll(name, ":", "-")
}

// agyInstalledFindings checks every installed agy SKILL.md for frontmatter
// that Antigravity CLI accepts: only name and description, with a
// lowercase-hyphen name that matches a skill directory directly under the
// agy skills root.
func agyInstalledFindings(sk state.Skill) []string {
	target, ok := sk.Targets[config.AgyTarget]
	if !ok {
		return nil
	}
	root := filepath.Clean(hostpaths.AgySkillsDir())
	var findings []string
	for _, file := range target.Files {
		if filepath.Base(file.Path) != "SKILL.md" {
			continue
		}
		dir := filepath.Dir(file.Path)
		if filepath.Dir(dir) != root {
			continue
		}
		b, err := os.ReadFile(file.Path)
		if err != nil {
			continue
		}
		if err := ValidateAgySkillFile(b, filepath.Base(dir)); err != nil {
			findings = append(findings, fmt.Sprintf("agy skill %s: %v", file.Path, err))
		}
	}
	if !agyTargetHasEntryPoint(target, root) {
		findings = append(findings, fmt.Sprintf("agy target has no SKILL.md at %s/<name>/SKILL.md, so agy cannot discover it", root))
	}
	return findings
}

func agyTargetHasEntryPoint(target state.TargetRecord, root string) bool {
	for _, file := range target.Files {
		if filepath.Base(file.Path) == "SKILL.md" && filepath.Dir(filepath.Dir(file.Path)) == root {
			return true
		}
	}
	return false
}

// ValidateAgySkillFile checks SKILL.md content against the agy skill rules.
func ValidateAgySkillFile(content []byte, dirName string) error {
	meta, err := parseFrontmatter(content)
	if err != nil {
		return err
	}
	var extra []string
	for key := range meta {
		if key != "name" && key != "description" {
			extra = append(extra, key)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		return fmt.Errorf("frontmatter has unsupported keys %v; agy reads only name and description", extra)
	}
	name, _ := meta["name"].(string)
	if !config.AgySkillNamePattern.MatchString(name) {
		return fmt.Errorf("name %q must be lowercase and hyphenated", name)
	}
	if name != dirName {
		return fmt.Errorf("name %q does not match directory %q", name, dirName)
	}
	if desc, _ := meta["description"].(string); desc == "" {
		return fmt.Errorf("description is required")
	}
	return nil
}

func parseFrontmatter(content []byte) (map[string]any, error) {
	content = bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(content, []byte("---\n")) {
		return nil, fmt.Errorf("missing YAML frontmatter")
	}
	rest := content[len("---\n"):]
	end := bytes.Index(rest, []byte("\n---\n"))
	if end < 0 && bytes.HasSuffix(rest, []byte("\n---")) {
		end = len(rest) - len("\n---")
	}
	if end < 0 {
		return nil, fmt.Errorf("unterminated YAML frontmatter")
	}
	meta := map[string]any{}
	if err := yaml.Unmarshal(rest[:end], &meta); err != nil {
		return nil, fmt.Errorf("parse frontmatter: %w", err)
	}
	return meta, nil
}
