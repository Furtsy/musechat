package skill_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Furtsy/musechat/internal/skill"
)

// The repository copy documented for humans must match the embedded skill.
func TestRepositorySkillMatchesEmbedded(t *testing.T) {
	path := filepath.Join("..", "..", "skills", "musechat", "SKILL.md")
	repo, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(repo) != string(skill.Content) {
		t.Fatalf("%s differs from internal/skill/SKILL.md; copy one over the other", path)
	}
}
