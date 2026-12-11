// Package skills exposes the Phi skill parser without implicit discovery or
// invocation. Only explicit, trusted roots are read.
package skills

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	upstream "github.com/godeps/gopi/internal/skills"
)

type Skill struct {
	Name                   string
	Description            string
	Body                   string
	License                string
	Compatibility          string
	DisableModelInvocation bool
}
type item struct {
	skill Skill
	root  string
	dir   string
}
type Catalog struct{ items map[string]item }

const maxSkillBytes = 1 << 20

// Load follows ordered explicit roots; the first matching name wins. Invalid
// or oversized skill files are reported rather than silently installed.
// Directory symlinks are not traversed and file access is confined by os.Root.
func Load(roots ...string) (*Catalog, error) {
	c := &Catalog{items: map[string]item{}}
	for _, dir := range roots {
		if strings.TrimSpace(dir) == "" {
			return nil, errors.New("empty skill root")
		}
		abs, err := filepath.Abs(dir)
		if err != nil {
			return nil, err
		}
		root, err := os.OpenRoot(abs)
		if err != nil {
			return nil, err
		}
		err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || d.Name() != "SKILL.md" {
				return nil
			}
			if !d.Type().IsRegular() {
				return errors.New("skill file must be regular")
			}
			f, err := root.Open(name)
			if err != nil {
				return err
			}
			defer f.Close()
			st, err := f.Stat()
			if err != nil {
				return err
			}
			if !st.Mode().IsRegular() {
				return errors.New("skill must be a regular file")
			}
			raw, err := io.ReadAll(io.LimitReader(f, maxSkillBytes+1))
			if err != nil {
				return err
			}
			if len(raw) > maxSkillBytes {
				return errors.New("skill exceeds size limit")
			}
			s, err := upstream.ParseContent(filepath.Join(abs, filepath.FromSlash(name)), raw)
			if err != nil {
				return fmt.Errorf("parse skill %s: %w", name, err)
			}
			if strings.TrimSpace(s.Name) == "" || strings.TrimSpace(s.Description) == "" {
				return errors.New("skill name and description required")
			}
			key := strings.ToLower(s.Name)
			if _, ok := c.items[key]; !ok {
				c.items[key] = item{skill: Skill{Name: s.Name, Description: s.Description, Body: s.Body, License: s.License, Compatibility: s.Compatibility, DisableModelInvocation: s.DisableModelInvocation}, root: abs, dir: path.Dir(name)}
			}
			return nil
		})
		closeErr := root.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
	}
	return c, nil
}

// List omits skill bodies from the discovery roster. Hidden skills are
// included only when explicitly requested by the host.
func (c *Catalog) List(includeHidden bool) []Skill {
	out := make([]Skill, 0, len(c.items))
	for _, i := range c.items {
		if !includeHidden && i.skill.DisableModelInvocation {
			continue
		}
		s := i.skill
		s.Body = ""
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func (c *Catalog) Get(name string) (Skill, bool) {
	i, ok := c.items[strings.ToLower(name)]
	return i.skill, ok
}

// ReadResource is a read-only, size-bounded operation under an explicitly
// selected skill directory. Roots must be protected against hostile renames by
// the host. Skill instructions and resources are data, not authorization.
func (c *Catalog) ReadResource(name, relative string, maxBytes int64) ([]byte, error) {
	i, ok := c.items[strings.ToLower(name)]
	if !ok {
		return nil, errors.New("unknown skill")
	}
	if !fs.ValidPath(relative) || relative == "." || strings.Contains(relative, "\\") || maxBytes <= 0 || maxBytes > 16<<20 {
		return nil, errors.New("invalid skill resource or size limit")
	}
	root, err := os.OpenRoot(i.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	sub, err := root.OpenRoot(i.dir)
	if err != nil {
		return nil, err
	}
	defer sub.Close()
	st, err := sub.Stat(relative)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("resource must be regular file")
	}
	f, err := sub.Open(relative)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err = f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("resource must be regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, errors.New("resource exceeds limit")
	}
	return b, nil
}
