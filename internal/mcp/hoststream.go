package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// StreamConnector opens an explicitly host-managed duplex stdio carrier.
// Close must unblock pending reads and writes. The host owns any subprocess,
// sandbox, working directory, environment and process reaping.
type StreamConnector func(context.Context) (io.ReadWriteCloser, error)

type hostStream struct {
	connect StreamConnector
	timeout time.Duration
	stream  io.ReadWriteCloser
	reader  *bufio.Reader
	next    int64
}

func NewStreamClient(name string, connect StreamConnector, timeout time.Duration) (RawClient, error) {
	if name == "" || connect == nil || timeout <= 0 {
		return nil, errors.New("MCP stream connector and timeout required")
	}
	return newSession(name, &hostStream{connect: connect, timeout: timeout}), nil
}
func (t *hostStream) ensure(ctx context.Context) error {
	if t.stream != nil {
		return nil
	}
	stream, err := t.connect(ctx)
	if err != nil {
		return err
	}
	if stream == nil {
		return errors.New("nil MCP stream")
	}
	t.stream = stream
	t.reader = bufio.NewReader(stream)
	return nil
}
func (t *hostStream) close() error {
	if t.stream == nil {
		return nil
	}
	stream := t.stream
	t.stream = nil
	t.reader = nil
	return stream.Close()
}
func (t *hostStream) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	if err := t.ensure(ctx); err != nil {
		return nil, err
	}
	t.next++
	id := t.next
	data, err := marshalRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	stream, reader := t.stream, t.reader
	type result struct {
		raw json.RawMessage
		err error
	}
	done := make(chan result, 1)
	go func() {
		if _, e := stream.Write(append(data, '\n')); e != nil {
			done <- result{err: e}
			return
		}
		rpc, e := readResponse(reader, stream, id)
		if e != nil {
			done <- result{err: e}
			return
		}
		if rpc.Error == nil && len(rpc.Result) == 0 {
			done <- result{err: errors.New("MCP response missing result")}
			return
		}
		raw, e := resultOrError(method, rpc)
		done <- result{raw, e}
	}()
	select {
	case <-ctx.Done():
		_ = t.close()
		<-done
		return nil, desynchronizedError{err: ctx.Err()}
	case out := <-done:
		if out.err != nil {
			var serverErr *jsonRPCError
			if !errors.As(out.err, &serverErr) {
				_ = t.close()
				return nil, desynchronizedError{err: out.err}
			}
		}
		return out.raw, out.err
	}
}
func (t *hostStream) notify(ctx context.Context, method string, params map[string]any) error {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	if err := t.ensure(ctx); err != nil {
		return err
	}
	data, err := marshalNotification(method, params)
	if err != nil {
		return err
	}
	stream := t.stream
	done := make(chan error, 1)
	go func() { _, e := stream.Write(append(data, '\n')); done <- e }()
	select {
	case <-ctx.Done():
		_ = t.close()
		<-done
		return ctx.Err()
	case e := <-done:
		if e != nil {
			_ = t.close()
		}
		return e
	}
}
