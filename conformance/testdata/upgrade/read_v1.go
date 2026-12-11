// Build with the candidate/current v1 module. No old model may be called.
package main

import (
	"context"
	"fmt"
	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
	"iter"
	"os"
	"time"
)

type noModel struct{}

func (noModel) Stream(context.Context, ai.Request) iter.Seq2[ai.StreamEvent, error] {
	panic("replay attempted provider dispatch")
}
func main() {
	ctx := context.Background()
	s, db, e := durable.OpenSQLite(ctx, os.Args[1])
	must(e)
	defer db.Close()
	c, e := s.GetConversation(ctx, "existing")
	must(e)
	if c.ActiveTask == "" {
		panic("lost active task")
	}
	w, e := task.New(task.Config{Store: s, WorkerID: "v1", Version: "v1", LeaseTTL: time.Minute, Factory: func(context.Context, durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Source: noModel{}})
		return r, durable.Options{Binding: "b"}, e
	}})
	must(e)
	out, e := w.RunTask(ctx, c.ActiveTask)
	must(e)
	if out.State != durable.Succeeded || out.Result.Final == nil || out.Result.Final.Content != "already checkpointed" {
		panic("lost checkpoint")
	}
	h, e := s.ConversationHistory(ctx, "existing")
	must(e)
	if len(h) != 4 || h[1].Content != "old answer" || h[3].Content != "already checkpointed" {
		panic("lost history")
	}
	fmt.Println("v1 upgrade: original history and active checkpoint recovered; zero provider calls")
}
func must(e error) {
	if e != nil {
		panic(e)
	}
}
