package extension_test

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/ext/go/pxb"
	"github.com/godeps/gopi/extension"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
)

func TestPublicPXBModelInDurableWorker(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	host, peer := net.Pipe()
	defer host.Close()
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		defer peer.Close()
		rd, wr := pxb.NewReader(peer), pxb.NewWriter(peer)
		if e := wr.Write(pxb.TypeHello, 0, 0, pxb.EncodeHello(pxb.Hello{Name: "fixture", Protocol: pxb.ProtocolVersion})); e != nil {
			done <- e
			return
		}
		if _, e := rd.Read(); e != nil {
			done <- e
			return
		}
		if e := wr.Write(pxb.TypeRegisterModel, 0, 0, pxb.EncodeRegisterModel(pxb.RegisterModel{Name: "local-model", API: "OpenAI", Conn: pxb.ConnExt, ContextWindow: 8192})); e != nil {
			done <- e
			return
		}
		if e := wr.Write(pxb.TypeRegisterCommand, 0, 0, pxb.EncodeRegisterCommand(pxb.RegisterCommand{Name: "info"})); e != nil {
			done <- e
			return
		}
		if e := wr.Write(pxb.TypeReady, 0, 0, nil); e != nil {
			done <- e
			return
		}
		for {
			f, e := rd.Read()
			if e != nil {
				done <- e
				return
			}
			switch f.Type {
			case pxb.TypeModelInvoke:
				req, e := pxb.DecodeModelInvoke(f.Body)
				if e != nil {
					done <- e
					return
				}
				if req.Model != "local-model" {
					done <- fmt.Errorf("wrong model %q", req.Model)
					return
				}
				calls.Add(1)
				for _, ev := range []pxb.ModelStreamEvent{{Type: "delta", Content: "from extension"}, {Type: "done"}} {
					if e = wr.Write(pxb.TypeModelStream, pxb.FlagHasID, f.ID, pxb.EncodeModelStreamEvent(ev)); e != nil {
						done <- e
						return
					}
				}
			case pxb.TypeCommandInvoked:
				if e = wr.Write(pxb.TypeCommandResponse, pxb.FlagHasID, f.ID, pxb.EncodeCommandResponse(pxb.CommandResponse{OK: true, Submit: "proposal only"})); e != nil {
					done <- e
					return
				}
			case pxb.TypeShutdown:
				done <- nil
				return
			}
		}
	}()
	x, e := extension.AttachPXB(ctx, extension.PXBConfig{Name: "fixture", Stream: host, Authorize: func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error) { return false, nil }})
	require.NoError(t, e)
	defer x.Close()
	require.Len(t, x.Models(), 1)
	require.Len(t, x.Commands(), 1)
	_, e = x.CallCommand(ctx, "info", "", func(context.Context, string, string) (bool, error) { return false, nil })
	require.Error(t, e)
	cmd, e := x.CallCommand(ctx, "info", "", func(context.Context, string, string) (bool, error) { return true, nil })
	require.NoError(t, e)
	require.Equal(t, "proposal only", cmd.Submit)
	source, e := x.ModelSource("local-model", ai.ThinkConfig{}, func(context.Context, string, ai.Request) (bool, error) { return false, nil })
	require.NoError(t, e)
	client, e := ai.NewSource(source)
	require.NoError(t, e)
	_, e = client.Complete(ctx, ai.Request{}, false, nil)
	require.Error(t, e)
	require.Zero(t, calls.Load())
	source, e = x.ModelSource("local-model", ai.ThinkConfig{}, func(context.Context, string, ai.Request) (bool, error) { return true, nil })
	require.NoError(t, e)
	store, db, e := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "model.db"))
	require.NoError(t, e)
	defer db.Close()
	_, e = task.SubmitAgent(ctx, store, durable.TaskSpec{ID: "model-task", Binding: "pxb-v1", Version: "v1"}, gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "hello"}}})
	require.NoError(t, e)
	worker, e := task.New(task.Config{Store: store, WorkerID: "worker", Version: "v1", LeaseTTL: 5 * time.Second, Factory: func(context.Context, durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Source: source})
		return r, durable.Options{Binding: "pxb-v1"}, e
	}})
	require.NoError(t, e)
	out, e := worker.RunTask(ctx, "model-task")
	require.NoError(t, e)
	require.Equal(t, durable.Succeeded, out.State)
	require.Equal(t, "from extension", out.Result.Final.Content)
	_, e = worker.RunTask(ctx, "model-task")
	require.ErrorIs(t, e, durable.ErrNoTask)
	require.EqualValues(t, 1, calls.Load())
	require.NoError(t, x.Close())
	require.NoError(t, <-done)
}
