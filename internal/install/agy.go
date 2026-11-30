package install

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/charlesnpx/mise-en-place/internal/config"
	"github.com/charlesnpx/mise-en-place/internal/state"
	"gopkg.in/yaml.v3"
)

// agyInstalledFindings checks every installed agy SKILL.md for frontmatter
// that Antigravity CLI accepts: only name and description, with a
// lowercase-hyphen name that matches the skill directory.
func agyInstalledFindings(sk state.Skill) []string {
	target, ok := sk.Targets[config.AgyTarget]
	if !ok {
		return nil
	}
	var findings []string
	for _, file := range target.Files {
		if filepath.Base(file.Path) != "SKILL.md" {
			continue
		}
		b, err := os.ReadFile(file.Path)
		if err != nil {
			continue
		}
		if err := ValidateAgySkillFile(b, filepath.Base(filepath.Dir(file.Path))); err != nil {
			findings = append(findings, fmt.Sprintf("agy skill %s: %v", file.Path, err))
		}
	}
	return findings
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
	if end < 0 {
		return nil, fmt.Errorf("unterminated YAML frontmatter")
	}
	meta := map[string]any{}
	if err := yaml.Unmarshal(rest[:end], &meta); err != nil {
		return nil, fmt.Errorf("parse frontmatter: %w", err)
	}
	return meta, nil
}
