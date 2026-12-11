package codemode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"github.com/godeps/gopi"
	"io"
)

// StreamSandbox communicates with a host-provisioned interpreter over a
// single-use JSONL stream. Close must unblock reads/writes. GoPi launches
// no executable and grants no ambient I/O to the script.
type StreamSandbox struct {
	Connect func(context.Context) (io.ReadWriteCloser, error)
}
type scriptFrame struct {
	Type    string          `json:"type"`
	ID      int             `json:"id,omitempty"`
	Source  string          `json:"source,omitempty"`
	Tools   []string        `json:"tools,omitempty"`
	Name    string          `json:"name,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`
	Content string          `json:"content,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   string          `json:"error,omitempty"`
}

func (s StreamSandbox) Execute(ctx context.Context, source string, roster []string, call func(context.Context, string, json.RawMessage) (gopi.ToolResult, error)) (json.RawMessage, error) {
	if s.Connect == nil {
		return nil, errors.New("explicit sandbox connector required")
	}
	stream, e := s.Connect(ctx)
	if e != nil {
		return nil, e
	}
	if stream == nil {
		return nil, errors.New("sandbox connection missing")
	}
	defer stream.Close()
	stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
	defer stop()
	enc := json.NewEncoder(stream)
	scan := bufio.NewScanner(stream)
	scan.Buffer(make([]byte, 4096), 2*MaxBytes)
	if e = enc.Encode(scriptFrame{Type: "run", Source: source, Tools: roster}); e != nil {
		return nil, e
	}
	next := 1
	for scan.Scan() {
		var frame scriptFrame
		if e = json.Unmarshal(scan.Bytes(), &frame); e != nil {
			return nil, errors.New("invalid sandbox frame")
		}
		switch frame.Type {
		case "call":
			if frame.ID != next {
				return nil, errors.New("sandbox call out of order")
			}
			next++
			receipt, e := call(ctx, frame.Name, frame.Args)
			if e != nil {
				return nil, e
			}
			if e = enc.Encode(scriptFrame{Type: "receipt", ID: frame.ID, Content: receipt.Content}); e != nil {
				return nil, e
			}
		case "done":
			if !json.Valid(frame.Result) {
				return nil, errors.New("invalid sandbox result")
			}
			return frame.Result, nil
		case "error":
			return nil, errors.New("sandbox script failed")
		default:
			return nil, errors.New("unknown sandbox frame")
		}
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if e = scan.Err(); e != nil {
		return nil, e
	}
	return nil, errors.New("sandbox disconnected")
}
