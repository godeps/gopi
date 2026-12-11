package extension_test

import (
	"context"
	"encoding/json"
	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/ext/go/pxb"
	"github.com/godeps/gopi/extension"
	"github.com/stretchr/testify/require"
	"net"
	"testing"
)

func TestPublicPXBToolAndAuthorization(t *testing.T) {
	host, peer := net.Pipe()
	defer host.Close()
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
		if e := wr.Write(pxb.TypeRegisterTool, 0, 0, pxb.EncodeRegisterTool(pxb.RegisterTool{Name: "echo", SchemaJSON: []byte(`{"type":"object"}`)})); e != nil {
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
			case pxb.TypeToolInvoke:
				e = wr.Write(pxb.TypeToolResult, pxb.FlagHasID, f.ID, pxb.EncodeToolResult(pxb.ToolResultMsg{Content: "pong"}))
				if e != nil {
					done <- e
					return
				}
			case pxb.TypeShutdown:
				done <- nil
				return
			}
		}
	}()
	allowed := false
	x, e := extension.AttachPXB(t.Context(), extension.PXBConfig{Name: "fixture", Stream: host, Authorize: func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error) { return allowed, nil }})
	require.NoError(t, e)
	defer x.Close()
	require.Len(t, x.Tools(), 1)
	in := gopi.ToolIntent{Name: "echo", Args: json.RawMessage("{}")}
	r, e := x.Execute(t.Context(), durable.ToolRef{}, in)
	require.NoError(t, e)
	require.True(t, r.Failed)
	allowed = true
	r, e = x.Execute(t.Context(), durable.ToolRef{}, in)
	require.NoError(t, e)
	require.Equal(t, "pong", r.Content)
	require.NoError(t, x.Close())
	require.NoError(t, <-done)
}
