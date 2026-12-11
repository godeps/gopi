package extension_test

import (
	"context"
	"encoding/json"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/ext/go/pxb"
	"github.com/godeps/gopi/extension"
	"github.com/stretchr/testify/require"
)

func TestPublicInterceptAndNotificationBoundary(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	host, peer := net.Pipe()
	defer host.Close()
	done := make(chan error, 1)
	var intercepts atomic.Int32
	go func() {
		defer peer.Close()
		rd, wr := pxb.NewReader(peer), pxb.NewWriter(peer)
		send := func(typ uint16, body []byte) error { return wr.Write(typ, 0, 0, body) }
		if e := send(pxb.TypeHello, pxb.EncodeHello(pxb.Hello{Name: "fixture", Protocol: pxb.ProtocolVersion})); e != nil {
			done <- e
			return
		}
		if _, e := rd.Read(); e != nil {
			done <- e
			return
		}
		if e := send(pxb.TypeSubscribe, pxb.EncodeSubscribe(pxb.Subscribe{Intercept: []uint16{pxb.EvToolCall}})); e != nil {
			done <- e
			return
		}
		if e := send(pxb.TypeReady, nil); e != nil {
			done <- e
			return
		}
		if e := send(pxb.TypeNotify, pxb.EncodeNotify(pxb.NotifyMsg{Level: "info", Message: "ready"})); e != nil {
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
			case pxb.TypeIntercept:
				n := intercepts.Add(1)
				res := pxb.InterceptResp{}
				if n == 1 {
					res.Block = true
				} else if n == 2 {
					res.Input = []byte(`{"changed":true}`)
				}
				if e = wr.Write(pxb.TypeInterceptResponse, pxb.FlagHasID, f.ID, pxb.EncodeInterceptResp(res)); e != nil {
					done <- e
					return
				}
			case pxb.TypeShutdown:
				done <- nil
				return
			}
		}
	}()
	notices := make(chan pxb.NotifyMsg, 2)
	x, e := extension.AttachPXB(ctx, extension.PXBConfig{Name: "fixture", Stream: host, Notifications: notices, Authorize: func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error) { return false, nil }})
	require.NoError(t, e)
	defer x.Close()
	select {
	case n := <-notices:
		require.Equal(t, "ready", n.Message)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	allow := func(context.Context, pxb.InterceptReq) (bool, error) { return true, nil }
	calls := 0
	gate, e := x.GateTools(func(_ context.Context, _ durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
		calls++
		require.JSONEq(t, "{}", string(in.Args))
		return gopi.ToolResult{Content: "settled"}, nil
	}, allow)
	require.NoError(t, e)
	for i := 0; i < 3; i++ {
		result, e := gate(ctx, durable.ToolRef{OperationID: "op"}, gopi.ToolIntent{Name: "write", Args: json.RawMessage("{}")})
		require.NoError(t, e)
		require.Equal(t, i < 2, result.Failed)
	}
	require.Equal(t, 1, calls)
	require.EqualValues(t, 3, intercepts.Load())
	require.NoError(t, x.Close())
	require.NoError(t, <-done)
}
