package stdio

import (
	"context"
	"errors"
	"io"

	"github.com/godeps/gopi/ext/go/pxb"
	"github.com/godeps/gopi/internal/extension/loader"
)

// Attach owns a host-provisioned duplex PXB connection. The host must
// arrange process isolation and reaping, and Close must interrupt I/O.
func Attach(ctx context.Context, name, sessionID string, stream io.ReadWriteCloser) (*Transport, error) {
	if name == "" || stream == nil {
		return nil, errors.New("explicit PXB peer required")
	}
	t := &Transport{Manifest: loader.Manifest{Name: name}, stdin: stream, stdout: stream, wr: pxb.NewWriter(stream), rd: pxb.NewReader(stream), events: map[uint16]struct{}{}, intercept: map[uint16]struct{}{}, pending: map[uint32]chan frameResult{}, streams: map[uint32]*modelStream{}}
	// A library extension cannot request arbitrary host actions.
	t.SetHostSink(denySink{t})
	hs, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	if err := t.handshake(hs, "", sessionID); err != nil {
		t.terminate()
		return nil, err
	}
	go t.readLoop()
	return t, nil
}

type denySink struct{ t *Transport }

func (denySink) Notify(pxb.NotifyMsg) {}
func (s denySink) HostRequest(id uint32, hasID bool, _ pxb.HostRequest) {
	if hasID {
		s.t.ReplyHost(id, pxb.HostResult{OK: false, Error: "host capability not granted"})
	}
}
