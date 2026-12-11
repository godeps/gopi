// Build with the published v1.0.0-rc.2 module, not the current working tree.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"os"
	"time"
)

func main() {
	ctx := context.Background()
	s, db, e := durable.OpenSQLite(ctx, os.Args[1])
	must(e)
	defer db.Close()
	_, e = s.CreateConversation(ctx, durable.ConversationSpec{ID: "existing", Binding: "b", Version: "v1", Initial: gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "old fact"}, {Role: gopi.RoleAssistant, Content: "old answer"}}}})
	must(e)
	t, e := s.EnqueueConversation(ctx, "existing", "input", gopi.Message{Role: gopi.RoleUser, Content: "continue"})
	must(e)
	_, l, e := s.ClaimTaskID(ctx, t.TaskID, "rc2", "v1", time.Minute)
	must(e)
	r, e := s.OpenTaskRun(ctx, l, durable.Options{Binding: "b"})
	must(e)
	msg, _ := json.Marshal(gopi.Message{Role: gopi.RoleAssistant, Content: "already checkpointed"})
	_, e = r.Model(ctx, 0, mustRequest(s, ctx, t.TaskID), func(context.Context) (gopi.ModelStep, error) { return gopi.ModelStep{Response: msg}, nil })
	must(e)
	// Explicitly expire the lease only after the durable model commit.
	_, e = db.ExecContext(ctx, "UPDATE gopi_tasks SET lease_until=0 WHERE id=?", t.TaskID)
	must(e)
	fmt.Println("RC2 checkpoint committed")
}
func must(e error) {
	if e != nil {
		panic(e)
	}
}
func mustRequest(s *durable.Store, ctx context.Context, id string) json.RawMessage {
	t, e := s.GetTask(ctx, id)
	must(e)
	return t.Request
}
