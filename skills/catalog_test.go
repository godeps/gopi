package skills_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/godeps/gopi/skills"
	"github.com/stretchr/testify/require"
)

func TestExplicitCatalogAndResourceBoundary(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "review")
	require.NoError(t, os.Mkdir(dir, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: review\ndescription: check notes\n---\nReview instructions"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "guide.txt"), []byte("guide"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "other.txt"), []byte("outside"), 0600))
	c, err := skills.Load(root)
	require.NoError(t, err)
	require.Len(t, c.List(false), 1)
	require.Empty(t, c.List(false)[0].Body)
	s, ok := c.Get("review")
	require.True(t, ok)
	require.Equal(t, "Review instructions", s.Body)
	b, err := c.ReadResource("review", "guide.txt", 32)
	require.NoError(t, err)
	require.Equal(t, "guide", string(b))
	_, err = c.ReadResource("review", "../other.txt", 32)
	require.Error(t, err)
	if err = os.Symlink(filepath.Join(root, "other.txt"), filepath.Join(dir, "escape")); err == nil {
		_, err = c.ReadResource("review", "escape", 32)
		require.Error(t, err)
	}
}
