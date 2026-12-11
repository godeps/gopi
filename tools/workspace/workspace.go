// Package workspace provides explicitly scoped coding tools. The caller
// owns the root directory and its authorization, and must prevent hostile
// concurrent changes to that directory. No subprocess or ambient path is
// exposed. Mutations are compare-and-swap operations with verifiable receipts.
package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/tools"
)

const maxFile = 1 << 20

type Config struct {
	Root      string
	Authorize tools.Authorizer
	Writes    bool
}
type Workspace struct {
	root      *os.Root
	mu        sync.Mutex
	registry  *tools.Registry
	writes    bool
	authorize tools.Authorizer
}
type args struct {
	Path     string `json:"path"`
	Text     string `json:"text,omitempty"`
	Expected string `json:"expected,omitempty"`
	Old      string `json:"old,omitempty"`
	New      string `json:"new,omitempty"`
}

func decode(raw json.RawMessage, kind string) (args, error) {
	var a args
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if len(raw) > 2*maxFile || d.Decode(&a) != nil || d.Decode(new(any)) != io.EOF {
		return a, errors.New("invalid arguments")
	}
	if !fs.ValidPath(a.Path) || strings.ContainsAny(a.Path, "\\:") || a.Path == "." && kind != "list" {
		return a, errors.New("invalid relative path")
	}
	for _, p := range strings.Split(a.Path, "/") {
		if p == ".git" || strings.HasPrefix(p, ".gopi-") {
			return a, errors.New("reserved path")
		}
	}
	switch kind {
	case "read", "list":
		if a.Text != "" || a.Expected != "" || a.Old != "" || a.New != "" {
			return a, errors.New("unexpected argument")
		}
	case "write":
		if a.Expected == "" || a.Old != "" || a.New != "" {
			return a, errors.New("expected digest required")
		}
	case "edit":
		if a.Expected == "" || a.Expected == "absent" || a.Old == "" || a.Text != "" {
			return a, errors.New("edit requires digest and original text")
		}
	}
	return a, nil
}
func digest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }
func (w *Workspace) pathCheck(name string, allowAbsent bool) error {
	if name == "." {
		return nil
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		st, e := w.root.Lstat(strings.Join(parts[:i+1], "/"))
		if e != nil {
			if allowAbsent && i == len(parts)-1 && errors.Is(e, fs.ErrNotExist) {
				return nil
			}
			return e
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			return errors.New("symlink paths are not exposed")
		}
		if i < len(parts)-1 && !st.IsDir() {
			return errors.New("invalid parent directory")
		}
	}
	return nil
}
func (w *Workspace) read(name string) ([]byte, fs.FileMode, error) {
	if e := w.pathCheck(name, false); e != nil {
		return nil, 0, e
	}
	st, e := w.root.Lstat(name)
	if e != nil {
		return nil, 0, e
	}
	if !st.Mode().IsRegular() {
		return nil, 0, errors.New("regular files only")
	}

	f, e := w.root.Open(name)
	if e != nil {
		return nil, 0, e
	}
	defer f.Close()
	st, e = f.Stat()
	if e != nil {
		return nil, 0, e
	}
	if !st.Mode().IsRegular() {
		return nil, 0, errors.New("regular files only")
	}
	b, e := io.ReadAll(io.LimitReader(f, maxFile+1))
	if e != nil {
		return nil, 0, e
	}
	if len(b) > maxFile {
		return nil, 0, errors.New("file too large")
	}
	return b, st.Mode().Perm(), nil
}
func New(c Config) (*Workspace, error) {
	if c.Root == "" || c.Authorize == nil {
		return nil, errors.New("explicit workspace root and authorization required")
	}
	root, e := os.OpenRoot(c.Root)
	if e != nil {
		return nil, e
	}
	w := &Workspace{root: root, writes: c.Writes, authorize: c.Authorize}
	schema := func(properties, required string) json.RawMessage {
		return json.RawMessage(`{"type":"object","properties":{` + properties + `},"required":[` + required + `],"additionalProperties":false}`)
	}
	p := `"path":{"type":"string"}`
	entries := []tools.Registration{}
	add := func(name, desc, kind string, schema json.RawMessage) {
		entries = append(entries, tools.Registration{
			Definition: gopi.Tool{Name: name, Description: desc, InputSchema: schema},
			Validate:   func(raw json.RawMessage) error { _, e := decode(raw, kind); return e },
			Invoke: func(ctx context.Context, ref durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
				return w.invoke(ctx, ref, in, kind)
			},
		})
	}
	add("read_file", "Read a bounded text file and return its SHA-256 digest", "read", schema(p, `"path"`))
	add("list_files", "List entries in a bounded workspace directory", "list", schema(p, `"path"`))
	if c.Writes {
		add("write_file", "Write a text file only if the expected digest matches; use absent for a new file", "write", schema(p+`,"text":{"type":"string"},"expected":{"type":"string"}`, `"path","text","expected"`))
		add("edit_file", "Replace one exact text occurrence at a matching digest", "edit", schema(p+`,"old":{"type":"string"},"new":{"type":"string"},"expected":{"type":"string"}`, `"path","old","new","expected"`))
	}
	w.registry, e = tools.New(entries, c.Authorize)
	if e != nil {
		root.Close()
		return nil, e
	}
	return w, nil
}
func (w *Workspace) Catalog() []gopi.Tool { return w.registry.Catalog() }
func (w *Workspace) Execute(ctx context.Context, ref durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
	return w.registry.Execute(ctx, ref, in)
}
func (w *Workspace) Close() error { return w.root.Close() }
func result(v any) (gopi.ToolResult, error) {
	b, e := json.Marshal(v)
	return gopi.ToolResult{Content: string(b)}, e
}
func failed() (gopi.ToolResult, error) { return gopi.ToolResult{Failed: true}, nil }
func (w *Workspace) invoke(ctx context.Context, ref durable.ToolRef, in gopi.ToolIntent, kind string) (gopi.ToolResult, error) {
	a, e := decode(in.Args, kind)
	if e != nil {
		return failed()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if e = ctx.Err(); e != nil {
		return gopi.ToolResult{}, e
	}
	switch kind {
	case "read":
		b, _, e := w.read(a.Path)
		if e != nil {
			return failed()
		}
		return result(map[string]string{"text": string(b), "sha256": digest(b)})
	case "list":
		if e := w.pathCheck(a.Path, false); e != nil {
			return failed()
		}
		st, e := w.root.Lstat(a.Path)
		if e != nil || !st.IsDir() {
			return failed()
		}
		f, e := w.root.Open(a.Path)
		if e != nil {
			return failed()
		}
		defer f.Close()
		items, e := f.ReadDir(1001)
		if e != nil && e != io.EOF {
			return failed()
		}
		if len(items) > 1000 {
			return failed()
		}
		var names []string
		for _, item := range items {
			if item.Name() == ".git" || strings.HasPrefix(item.Name(), ".gopi-") {
				continue
			}
			name := item.Name()
			if item.IsDir() {
				name += "/"
			}
			names = append(names, name)
		}
		sort.Strings(names)
		return result(names)
	case "write", "edit":
		if !w.writes || len(ref.OperationID) != 64 {
			return failed()
		}
		if _, e := hex.DecodeString(ref.OperationID); e != nil {
			return failed()
		}
		return w.write(ctx, ref, a, kind)
	default:
		return failed()
	}
}
func (w *Workspace) write(ctx context.Context, ref durable.ToolRef, a args, kind string) (gopi.ToolResult, error) {
	// Refuse symlink targets and preserve regular file permissions.
	if e := w.pathCheck(a.Path, true); e != nil {
		return failed()
	}
	st, e := w.root.Lstat(a.Path)
	if e == nil && !st.Mode().IsRegular() {
		return failed()
	}
	if e != nil && !errors.Is(e, fs.ErrNotExist) {
		return failed()
	}
	old, mode, e := w.read(a.Path)
	absent := errors.Is(e, fs.ErrNotExist)
	if e != nil && !absent {
		return failed()
	}
	if absent {
		mode = 0600
	}
	oldDigest := digest(old)
	if absent {
		oldDigest = "absent"
	}
	if oldDigest != a.Expected {
		return failed()
	}
	next := []byte(a.Text)
	if kind == "edit" {
		if absent || strings.Count(string(old), a.Old) != 1 {
			return failed()
		}
		next = []byte(strings.Replace(string(old), a.Old, a.New, 1))
	}
	if len(next) > maxFile {
		return failed()
	}
	// The receipt intent is written and synced before mutation. On restart,
	// Reconcile can distinguish completed, untouched and unknown outcomes.
	receipt := writeReceipt{Path: a.Path, Expected: a.Expected, After: digest(next), Intent: digestArgs(a, kind)}
	raw, e := json.Marshal(receipt)
	if e != nil {
		return gopi.ToolResult{}, e
	}
	if e = w.saveIntent(ref.OperationID, raw); e != nil {
		return gopi.ToolResult{}, e
	}
	if e = ctx.Err(); e != nil {
		return gopi.ToolResult{}, e
	}
	tmp := path.Join(path.Dir(a.Path), ".gopi-"+ref.OperationID+".tmp")
	f, e := w.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if e != nil {
		return gopi.ToolResult{}, e
	}
	defer w.root.Remove(tmp)
	if _, e = f.Write(next); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return gopi.ToolResult{}, e
	}
	if closeErr != nil {
		return gopi.ToolResult{}, closeErr
	}
	// Caller owns exclusive access to workspace writes; do not use this
	// adapter on a root with hostile external writers.
	b, _, e := w.read(a.Path)
	current := digest(b)
	if errors.Is(e, fs.ErrNotExist) {
		current = "absent"
	} else if e != nil {
		return gopi.ToolResult{}, e
	}
	if current != oldDigest {
		return gopi.ToolResult{}, errors.New("workspace changed")
	}
	if e = w.root.Rename(tmp, a.Path); e != nil {
		return gopi.ToolResult{}, e
	}
	return result(map[string]string{"path": a.Path, "sha256": receipt.After})
}

type writeReceipt struct{ Path, Expected, After, Intent string }

func digestArgs(a args, kind string) string {
	b, _ := json.Marshal(struct {
		Kind string
		Args args
	}{kind, a})
	return digest(b)
}
func (w *Workspace) saveIntent(id string, raw []byte) error {
	f, e := w.root.OpenFile(".gopi-"+id+".receipt", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(raw)
	if e == nil {
		e = f.Sync()
	}
	return errors.Join(e, f.Close())
}

// Reconcile is read-only and never retries an uncertain write. It proves
// the intended final digest is present. Untouched or divergent files stay
// blocked for explicit host resolution; read-only tools are not replayed.
func (w *Workspace) Reconcile(ctx context.Context, ref durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, bool, error) {
	kind := ""
	switch in.Name {
	case "write_file":
		kind = "write"
	case "edit_file":
		kind = "edit"
	default:
		return gopi.ToolResult{}, false, nil
	}
	if !w.writes || len(ref.OperationID) != 64 {
		return gopi.ToolResult{}, false, nil
	}
	if _, e := hex.DecodeString(ref.OperationID); e != nil {
		return gopi.ToolResult{}, false, nil
	}
	a, e := decode(in.Args, kind)
	if e != nil {
		return gopi.ToolResult{}, false, e
	}
	allowed, e := w.authorize(ctx, ref, gopi.ToolIntent{Name: in.Name, Args: append(json.RawMessage(nil), in.Args...)})
	if e != nil || !allowed {
		return gopi.ToolResult{}, false, e
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if e = ctx.Err(); e != nil {
		return gopi.ToolResult{}, false, e
	}
	raw, _, e := w.read(".gopi-" + ref.OperationID + ".receipt")
	if errors.Is(e, fs.ErrNotExist) {
		return gopi.ToolResult{}, false, nil
	}
	if e != nil {
		return gopi.ToolResult{}, false, e
	}
	var rec writeReceipt
	if json.Unmarshal(raw, &rec) != nil || rec.Path != a.Path || rec.Intent != digestArgs(a, kind) || rec.Expected != a.Expected {
		return gopi.ToolResult{}, false, errors.New("workspace receipt mismatch")
	}
	b, _, e := w.read(a.Path)
	if e != nil || digest(b) != rec.After {
		return gopi.ToolResult{}, false, nil
	}
	res, e := result(map[string]string{"path": rec.Path, "sha256": rec.After})
	return res, e == nil, e
}
