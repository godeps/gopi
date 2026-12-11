package ai

import (
	"context"
	"errors"
	"iter"

	"github.com/godeps/gopi/ext/go/pxb"
	"github.com/godeps/gopi/internal/llm/extmodel"
)

// PXBStream is a host-provisioned extension model carrier. The caller
// authorizes the selected model and request before opening the stream.
type PXBStream func(context.Context, pxb.ModelInvoke) iter.Seq2[pxb.ModelStreamEvent, error]

type pxbSource struct {
	model  string
	config ModelConfig
	stream PXBStream
}

// NewPXBSource reuses the existing Phi PXB model codec/accumulator. It is
// deliberately not a Compactor: the legacy wire has no reliable truncation
// or output-limit signal. The host must supply a compaction-capable model.
func NewPXBSource(name string, think ThinkConfig, stream PXBStream) (Source, error) {
	if name == "" || stream == nil {
		return nil, errors.New("explicit PXB model and stream required")
	}
	return &pxbSource{model: name, config: ModelConfig{Name: name, Think: think}, stream: stream}, nil
}
func (s *pxbSource) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		tools, err := definitions(req)
		if err != nil {
			yield(StreamEvent{}, err)
			return
		}
		c := extmodel.New(s.model, func(ctx context.Context, in pxb.ModelInvoke) (iter.Seq2[pxb.ModelStreamEvent, error], error) {
			stream := s.stream(ctx, in)
			if stream == nil {
				return nil, errors.New("no PXB model stream")
			}
			return stream, nil
		}, s.config, tools, req.System)
		for ev, e := range c.Stream(ctx, req.History) {
			if !yield(ev, e) || e != nil {
				return
			}
		}
	}
}
