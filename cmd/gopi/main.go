// Command gopi is a standalone consumer of the public SDK. It intentionally
// starts with an empty tool roster and does not load ambient CLI config.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/godeps/gopi/conversation"
	"github.com/godeps/gopi/session"
	"github.com/godeps/gopi/tools/workspace"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
)

const executionVersion = "gopi-cli-v1"

type command struct {
	Method  string `json:"method"`
	ID      string `json:"id"`
	Prompt  string `json:"prompt,omitempty"`
	InputID string `json:"input_id,omitempty"`
	After   int64  `json:"after,omitempty"`
	Limit   int    `json:"limit,omitempty"`
}
type settings struct {
	endpoint, model, api, account, keyEnv string
	root                                  string
	writes                                bool
	workspace                             *workspace.Workspace
}

func (s settings) binding() (string, error) {
	if s.endpoint == "" || s.model == "" || s.account == "" {
		return "", errors.New("explicit endpoint, model and account scope required")
	}
	values := []string{executionVersion, s.endpoint, s.model, s.api, s.account}
	if s.workspace != nil {
		values = append(values, "workspace-v1", s.root, fmt.Sprint(s.writes))
	}
	raw, _ := json.Marshal(values)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), nil
}
func (s settings) tools() []gopi.Tool {
	if s.workspace == nil {
		return nil
	}
	return s.workspace.Catalog()
}
func (s settings) worker(store *durable.Store, getenv func(string) string) (*task.Worker, error) {
	binding, e := s.binding()
	if e != nil {
		return nil, e
	}
	key := ""
	if s.keyEnv != "" {
		key = getenv(s.keyEnv)
		if key == "" {
			return nil, errors.New("specified credential environment variable is empty")
		}
	}
	runner, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: s.model, API: gopi.RouterType(s.api), BaseURL: s.endpoint, APIKey: key}})
	if e != nil {
		return nil, errors.New("invalid model configuration")
	}
	return task.New(task.Config{Store: store, WorkerID: fmt.Sprintf("cli-%d", os.Getpid()), Version: executionVersion, LeaseTTL: 30 * time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		if t.Binding != binding || t.ParentID != "" {
			return nil, durable.Options{}, durable.ErrChanged
		}
		o := durable.Options{Binding: binding}
		if s.workspace != nil {
			o.Execute = s.workspace.Execute
			o.ReconcileTool = s.workspace.Reconcile
		}
		return runner, o, nil
	}})
}
func (s settings) conversation(ctx context.Context, store *durable.Store, id string) (*conversation.Conversation, error) {
	binding, e := s.binding()
	if e != nil {
		return nil, e
	}
	c, e := conversation.Open(ctx, store, id)
	if errors.Is(e, sql.ErrNoRows) {
		c, e = conversation.New(ctx, store, durable.ConversationSpec{ID: id, Binding: binding, Version: executionVersion, Initial: gopi.Request{Tools: s.tools()}})
	}
	if e != nil {
		return nil, e
	}
	state, e := c.State(ctx)
	if e != nil {
		return nil, e
	}
	expected, _ := json.Marshal(s.tools())
	actual, _ := json.Marshal(state.Context.Tools)
	if state.Binding != binding || state.Version != executionVersion || string(expected) != string(actual) {
		return nil, durable.ErrChanged
	}
	return c, nil
}
func (s settings) send(ctx context.Context, store *durable.Store, c command, getenv func(string) string) (any, error) {
	if c.InputID == "" || strings.TrimSpace(c.Prompt) == "" || len(c.Prompt) > 1<<20 {
		return nil, errors.New("explicit input ID and prompt required")
	}
	conv, e := s.conversation(ctx, store, c.ID)
	if e != nil {
		return nil, e
	}
	// Resolve configuration before admitting input.
	worker, e := s.worker(store, getenv)
	if e != nil {
		return nil, e
	}
	turn, e := conv.Prompt(ctx, c.InputID, gopi.Message{Role: gopi.RoleUser, Content: c.Prompt})
	if e != nil {
		return nil, e
	}
	state, e := conv.State(ctx)
	if e != nil {
		return nil, e
	}
	if state.ActiveTask == turn.TaskID {
		_, runErr := worker.RunTask(ctx, turn.TaskID)
		if runErr != nil && !errors.Is(runErr, durable.ErrNoTask) {
			// Return persisted state instead of exposing provider response bodies.
			t, e := store.GetTask(ctx, turn.TaskID)
			if e != nil {
				return nil, e
			}
			return t, nil
		}
	}
	if t, e := store.GetTask(ctx, turn.TaskID); e == nil {
		return t, nil
	}
	return turn, nil
}
func chat(ctx context.Context, store *durable.Store, s settings, id string, in io.Reader, out io.Writer, getenv func(string) string) error {
	if id == "" {
		return errors.New("conversation ID required")
	}
	conv, e := s.conversation(ctx, store, id)
	if e != nil {
		return e
	}
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 4096), 1<<20)
	enc := json.NewEncoder(out)
	for {
		if _, e = fmt.Fprint(out, "gopi> "); e != nil {
			return e
		}
		if !scan.Scan() {
			return scan.Err()
		}
		line := strings.TrimSpace(scan.Text())
		if line == "" {
			continue
		}
		switch line {
		case "/quit", "/exit":
			return nil
		case "/history":
			v, e := conv.History(ctx)
			if e != nil {
				return e
			}
			if e = enc.Encode(v); e != nil {
				return e
			}
		case "/status":
			v, e := conv.State(ctx)
			if e != nil {
				return e
			}
			if e = enc.Encode(v); e != nil {
				return e
			}
		case "/work":
			state, e := conv.State(ctx)
			if e != nil {
				return e
			}
			if state.ActiveTask == "" {
				fmt.Fprintln(out, "No active task.")
				continue
			}
			v, e := dispatch(ctx, store, s, command{Method: "work", ID: state.ActiveTask}, getenv)
			if e != nil {
				return e
			}
			if e = enc.Encode(v); e != nil {
				return e
			}
		case "/resume":
			if e = conv.Resume(ctx); e != nil {
				fmt.Fprintln(out, "Conversation cannot be resumed:", e)
			}
		default:
			state, e := conv.State(ctx)
			if e != nil {
				return e
			}
			if state.Paused || state.ActiveTask != "" {
				fmt.Fprintln(out, "Conversation has unfinished work. Use /status, /work or explicit task reconciliation.")
				continue
			}
			inputID := rand.Text()
			v, e := s.send(ctx, store, command{ID: id, InputID: inputID, Prompt: line}, getenv)
			if e != nil {
				return e
			}
			if t, ok := v.(durable.Task); ok && t.State == durable.Succeeded {
				var r gopi.Result
				if json.Unmarshal(t.Result, &r) == nil && r.Final != nil {
					fmt.Fprintln(out, r.Final.Content)
					continue
				}
			}
			if e = enc.Encode(v); e != nil {
				return e
			}
		}
		if e = ctx.Err(); e != nil {
			return e
		}
	}
}
func dispatch(ctx context.Context, store *durable.Store, s settings, c command, getenv func(string) string) (any, error) {
	if c.ID == "" || len(c.ID) > 256 {
		return nil, errors.New("explicit task ID required")
	}
	switch c.Method {
	case "send":
		return s.send(ctx, store, c, getenv)
	case "conversation":
		return store.GetConversation(ctx, c.ID)
	case "history":
		return store.ConversationHistory(ctx, c.ID)
	case "resume-conversation":
		return struct{ ID string }{c.ID}, store.ResumeConversation(ctx, c.ID)
	case "status":
		return store.GetTask(ctx, c.ID)
	case "events":
		if c.Limit == 0 {
			c.Limit = 100
		}
		return store.TaskEvents(ctx, c.ID, c.After, c.Limit)
	case "cancel":
		return store.RequestCancellation(ctx, c.ID)
	case "resume":
		return struct{ ID string }{c.ID}, store.ResumeTask(ctx, c.ID)
	case "submit", "run", "work":
	default:
		return nil, errors.New("unknown method")
	}
	binding, err := s.binding()
	if err != nil {
		return nil, err
	}
	if c.Method != "work" {
		if strings.TrimSpace(c.Prompt) == "" || len(c.Prompt) > 1<<20 {
			return nil, errors.New("explicit prompt required")
		}
		t, err := task.SubmitAgent(ctx, store, durable.TaskSpec{ID: c.ID, Binding: binding, Version: executionVersion}, gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: c.Prompt}}, Tools: s.tools()})
		if err != nil {
			return nil, err
		}
		if c.Method == "submit" {
			return t, nil
		}
	}
	t, err := store.GetTask(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	if t.Version != executionVersion || t.Binding != binding || t.ParentID != "" {
		return nil, durable.ErrChanged
	}
	if t.State.Terminal() || t.State == durable.Blocked || t.State == durable.Waiting {
		return t, nil
	}
	worker, err := s.worker(store, getenv)
	if err != nil {
		return nil, err
	}
	_, err = worker.RunTask(ctx, c.ID)
	// The task ledger contains a safe public state for provider failures.
	// Do not print provider error bodies (which may contain credentials).
	if err != nil && !errors.Is(err, durable.ErrNoTask) {
		return store.GetTask(ctx, c.ID)
	}
	return store.GetTask(ctx, c.ID)
}
func runCLI(ctx context.Context, args []string, in io.Reader, out io.Writer, getenv func(string) string) error {
	if len(args) == 0 {
		return errors.New("usage: gopi <run|submit|work|status|events|cancel|resume|chat|send|conversation|history|resume-conversation|import-session|rpc> --db PATH [options]")
	}
	method := args[0]
	if method == "version" {
		if len(args) != 1 {
			return errors.New("version takes no options")
		}
		_, e := fmt.Fprintln(out, "gopi "+gopi.Version)
		return e
	}
	flags := flag.NewFlagSet(method, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var s settings
	var path, id, prompt, inputID, sessionFile string
	var after int64
	var limit int
	flags.StringVar(&path, "db", "", "explicit SQLite database path")
	flags.StringVar(&s.endpoint, "endpoint", "", "model base URL")
	flags.StringVar(&s.model, "model", "", "model name")
	flags.StringVar(&s.api, "api", string(gopi.OpenAI), "provider protocol")
	flags.StringVar(&s.account, "account", "", "non-secret account scope")
	flags.StringVar(&s.keyEnv, "key-env", "", "explicit credential environment variable name")
	flags.StringVar(&id, "id", "", "stable task ID")
	flags.StringVar(&prompt, "prompt", "", "user message")
	flags.StringVar(&inputID, "input-id", "", "stable conversation input ID")
	flags.StringVar(&sessionFile, "session-file", "", "offline settled legacy JSONL session")
	flags.StringVar(&s.root, "workspace", "", "explicit workspace root (read-only unless --write)")
	flags.BoolVar(&s.writes, "write", false, "allow compare-and-swap workspace edits")
	flags.Int64Var(&after, "after", 0, "event cursor")
	flags.IntVar(&limit, "limit", 100, "event limit")
	if err := flags.Parse(args[1:]); err != nil {
		return errors.New("invalid CLI flags")
	}
	if path == "" || flags.NArg() != 0 {
		return errors.New("explicit database path required")
	}
	if s.writes && s.root == "" {
		return errors.New("--write requires an explicit workspace")
	}
	if s.root != "" {
		root, e := filepath.Abs(s.root)
		if e != nil {
			return e
		}
		root, e = filepath.EvalSymlinks(root)
		if e != nil {
			return e
		}
		// The database and its WAL must not be included in the tool roster.
		if strings.HasPrefix(path, "file:") || path == ":memory:" {
			return errors.New("workspace CLI requires a regular database path")
		}
		dbPath, e := filepath.Abs(path)
		if e != nil {
			return e
		}
		parent, e := filepath.EvalSymlinks(filepath.Dir(dbPath))
		if e != nil {
			return e
		}
		dbPath = filepath.Join(parent, filepath.Base(dbPath))
		if resolved, e := filepath.EvalSymlinks(dbPath); e == nil {
			dbPath = resolved
		} else if !os.IsNotExist(e) {
			return e
		}
		relative, e := filepath.Rel(root, dbPath)
		if e != nil || relative == "." || (!strings.HasPrefix(relative, ".."+string(filepath.Separator)) && relative != "..") {
			return errors.New("database must be outside workspace")
		}
		s.root = root
		s.workspace, e = workspace.New(workspace.Config{Root: root, Writes: s.writes, Authorize: func(ctx context.Context, _ durable.ToolRef, _ gopi.ToolIntent) (bool, error) {
			return ctx.Err() == nil, ctx.Err()
		}})
		if e != nil {
			return e
		}
		defer s.workspace.Close()
	}
	store, db, err := durable.OpenSQLite(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	if method == "chat" {
		return chat(ctx, store, s, id, in, out, getenv)
	}
	enc := json.NewEncoder(out)
	if method == "import-session" {
		binding, e := s.binding()
		if e != nil {
			return e
		}
		c, e := session.ImportSQL(ctx, store, sessionFile, durable.ConversationSpec{ID: id, Binding: binding, Version: executionVersion, Initial: gopi.Request{Tools: s.tools()}})
		if e != nil {
			return e
		}
		return enc.Encode(c)
	}
	if method != "rpc" {
		v, e := dispatch(ctx, store, s, command{Method: method, ID: id, Prompt: prompt, InputID: inputID, After: after, Limit: limit}, getenv)
		if e != nil {
			return e
		}
		return enc.Encode(v)
	}
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 4096), 2<<20)
	for scan.Scan() {
		var c command
		if err := json.Unmarshal(scan.Bytes(), &c); err != nil {
			if err := enc.Encode(map[string]any{"error": "invalid_request"}); err != nil {
				return err
			}
			continue
		}
		value, err := dispatch(ctx, store, s, c, getenv)
		response := map[string]any{"id": c.ID}
		if err != nil {
			response["error"] = "request_failed"
		} else {
			response["result"] = value
		}
		if e := enc.Encode(response); e != nil {
			return e
		}
	}
	return scan.Err()
}
func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := runCLI(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "gopi:", err)
		os.Exit(1)
	}
}
