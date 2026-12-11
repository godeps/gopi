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
	return AttachWithNotifications(ctx, name, sessionID, stream, nil)
}
func AttachWithNotifications(ctx context.Context, name, sessionID string, stream io.ReadWriteCloser, notifications chan<- pxb.NotifyMsg) (*Transport, error) {

	if name == "" || stream == nil {
		return nil, errors.New("explicit PXB peer required")
	}
	t := &Transport{Manifest: loader.Manifest{Name: name}, stdin: stream, stdout: stream, wr: pxb.NewWriter(stream), rd: pxb.NewReader(stream), events: map[uint16]struct{}{}, intercept: map[uint16]struct{}{}, pending: map[uint32]chan frameResult{}, streams: map[uint32]*modelStream{}}
	// A library extension cannot request arbitrary host actions.
	t.SetHostSink(denySink{t, notifications})
	hs, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	if err := t.handshake(hs, "", sessionID); err != nil {
		t.terminate()
		return nil, err
	}
	go t.readLoop()
	return t, nil
}

type denySink struct {
	t             *Transport
	notifications chan<- pxb.NotifyMsg
}

func (s denySink) Notify(m pxb.NotifyMsg) {
	if len(m.Message) > 65536 || len(m.Status) > 65536 || len(m.Level) > 64 {
		return
	}
	select {
	case s.notifications <- m:
	default:
	}
}
func (s denySink) HostRequest(id uint32, hasID bool, _ pxb.HostRequest) {
	if hasID {
		s.t.ReplyHost(id, pxb.HostResult{OK: false, Error: "host capability not granted"})
	}
}
