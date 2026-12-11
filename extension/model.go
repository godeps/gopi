package extension

import (
	"context"
	"errors"
	"iter"
	"sort"

	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/ext/go/pxb"
)

type ModelInfo struct {
	Name          string
	ContextWindow int
	ImageEnabled  bool
	ThinkEnabled  bool
}
type ModelAuthorizer func(context.Context, string, ai.Request) (bool, error)
type gatedModel struct {
	name      string
	source    ai.Source
	authorize ModelAuthorizer
}

func (x *PXB) Models() []ModelInfo {
	if x.peer.Closed() {
		return nil
	}
	var out []ModelInfo
	for _, m := range x.peer.Models() {
		if m.Conn != pxb.ConnExt {
			continue
		}
		out = append(out, ModelInfo{m.Name, int(m.ContextWindow), m.ImageEnabled, m.ThinkEnabled})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ModelSource explicitly selects a registered extension-owned model. Model
// credentials and automatic direct-connect routes are never imported.
func (x *PXB) ModelSource(name string, think ai.ThinkConfig, authorize ModelAuthorizer) (ai.Source, error) {
	if authorize == nil {
		return nil, errors.New("explicit model authorization required")
	}
	matches := 0
	for _, m := range x.Models() {
		if m.Name == name {
			matches++
		}
	}
	if matches != 1 {
		return nil, errors.New("unknown or duplicate extension model")
	}
	source, err := ai.NewPXBSource(name, think, x.peer.StreamModel)
	if err != nil {
		return nil, err
	}
	return &gatedModel{name, source, authorize}, nil
}
func (m *gatedModel) Stream(ctx context.Context, req ai.Request) iter.Seq2[ai.StreamEvent, error] {
	return func(yield func(ai.StreamEvent, error) bool) {
		// Authorize a detached copy; policy cannot mutate admitted history/tools.
		raw, err := cloneRequest(req)
		if err != nil {
			yield(ai.StreamEvent{}, err)
			return
		}
		allowed, err := m.authorize(ctx, m.name, raw)
		if err != nil {
			yield(ai.StreamEvent{}, err)
			return
		}
		if !allowed {
			yield(ai.StreamEvent{}, errors.New("extension model not authorized"))
			return
		}
		if err = ctx.Err(); err != nil {
			yield(ai.StreamEvent{}, err)
			return
		}
		for ev, e := range m.source.Stream(ctx, req) {
			if !yield(ev, e) || e != nil {
				return
			}
		}
	}
}
