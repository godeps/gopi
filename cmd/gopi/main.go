// Command gopi is a standalone consumer of the public SDK. It intentionally
// starts with an empty tool roster and does not load ambient CLI config.
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
)

const executionVersion = "gopi-cli-v1"

type command struct {
	Method string `json:"method"`
	ID     string `json:"id"`
	Prompt string `json:"prompt,omitempty"`
	After  int64  `json:"after,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}
type settings struct{ endpoint, model, api, account, keyEnv string }

func (s settings) binding() (string, error) {
	if s.endpoint == "" || s.model == "" || s.account == "" {
		return "", errors.New("explicit endpoint, model and account scope required")
	}
	raw, _ := json.Marshal([]string{executionVersion, s.endpoint, s.model, s.api, s.account})
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), nil
}
func dispatch(ctx context.Context, store *durable.Store, s settings, c command, getenv func(string) string) (any, error) {
	if c.ID == "" || len(c.ID) > 256 {
		return nil, errors.New("explicit task ID required")
	}
	switch c.Method {
	case "status":
		return store.GetTask(ctx, c.ID)
	case "events":
		if c.Limit == 0 {
			c.Limit = 100
		}
		return store.TaskEvents(ctx, c.ID, c.After, c.Limit)
	case "cancel":
		return struct{ ID string }{c.ID}, store.CancelTask(ctx, c.ID)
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
		t, err := task.SubmitAgent(ctx, store, durable.TaskSpec{ID: c.ID, Binding: binding, Version: executionVersion}, gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: c.Prompt}}})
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
	key := ""
	if s.keyEnv != "" {
		key = getenv(s.keyEnv)
		if key == "" {
			return nil, errors.New("specified credential environment variable is empty")
		}
	}
	runner, err := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: s.model, API: gopi.RouterType(s.api), BaseURL: s.endpoint, APIKey: key}})
	if err != nil {
		return nil, errors.New("invalid model configuration")
	}
	worker, err := task.New(task.Config{Store: store, WorkerID: fmt.Sprintf("cli-%d", os.Getpid()), Version: executionVersion, LeaseTTL: 30 * time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		if t.Binding != binding || t.ParentID != "" {
			return nil, durable.Options{}, durable.ErrChanged
		}
		return runner, durable.Options{Binding: binding}, nil
	}})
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
		return errors.New("usage: gopi <run|submit|work|status|events|cancel|resume|rpc> --db PATH [options]")
	}
	method := args[0]
	flags := flag.NewFlagSet(method, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var s settings
	var path, id, prompt string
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
	flags.Int64Var(&after, "after", 0, "event cursor")
	flags.IntVar(&limit, "limit", 100, "event limit")
	if err := flags.Parse(args[1:]); err != nil {
		return errors.New("invalid CLI flags")
	}
	if path == "" || flags.NArg() != 0 {
		return errors.New("explicit database path required")
	}
	store, db, err := durable.OpenSQLite(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	enc := json.NewEncoder(out)
	if method != "rpc" {
		v, e := dispatch(ctx, store, s, command{Method: method, ID: id, Prompt: prompt, After: after, Limit: limit}, getenv)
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
