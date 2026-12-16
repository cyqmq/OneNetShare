package auth

import "context"

// Worker runs the configured auth provider's loop until ctx is canceled.
type Worker struct {
	cfg  Config
	sink Sink
}

// NewWorker creates an auth worker. sink may be nil (events are dropped).
func NewWorker(cfg Config, sink Sink) *Worker {
	return &Worker{cfg: cfg, sink: sink}
}

// Run resolves the configured provider and blocks in its loop until ctx is
// canceled. It returns the provider's error, or an error if no provider is
// registered under cfg.Provider.
func (w *Worker) Run(ctx context.Context) error {
	p, err := Resolve(w.cfg)
	if err != nil {
		return err
	}
	if w.sink == nil {
		w.sink = nopSink{}
	}
	return p.Run(ctx, w.cfg, w.sink)
}

// nopSink drops events (used when no sink is configured).
type nopSink struct{}

func (nopSink) Emit(Event) {}
