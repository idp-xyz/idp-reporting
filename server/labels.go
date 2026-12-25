package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"idp.local/reporting/labels"
	"idp.local/reporting/labels/phi"
)

// labelPoll is the time between two passes of the labels' sender. A release starts one at once in the server that took it; the rounds are for
// what waits for PHI, and for what another server took and could not send.
const labelPoll = 5 * time.Second

// openPHI makes the client of the phi section. A refusal names the variable or the field and never a value.
func openPHI(p *PHIConfig, getenv func(string) string) (*phi.Client, error) {
	key := getenv(p.AuthEnv)
	if key == "" {
		return nil, fmt.Errorf("the environment variable that phi.auth_env names is not set")
	}
	if p.CAFile != "" {
		if _, err := readTrustedFile("phi.ca_file", p.CAFile, publicFile, maxCertFileBytes); err != nil {
			return nil, err
		}
	}
	c, err := phi.New(p.Client(key))
	if err != nil {
		return nil, fmt.Errorf("the phi section is refused: its key must be 1 to 1024 printable ASCII characters without a space, and ca_file must hold a certificate (no value is shown)")
	}
	return c, nil
}

// wakeLabels starts a pass now. One that is asked for while another is running follows it.
func (s *Server) wakeLabels() {
	select {
	case s.labelWake <- struct{}{}:
	default:
	}
}

// labelLoop tells PHI what is waiting (L2). Every server on the store runs it; the store's locks and leases give each message to one of them.
// The request it is in when the drain begins ends on the work context; it takes up no other.
func (s *Server) labelLoop() {
	defer s.workers.Done()
	tick, stop := s.opts.labelTick(labelPoll)
	defer stop()
	for {
		select {
		case <-s.loopCtx.Done():
			return
		case <-tick:
		case <-s.labelWake:
		}
		s.labelOnce()
		if h := s.opts.hooks; h != nil && h.Labelled != nil {
			select {
			case h.Labelled <- struct{}{}:
			default:
			}
		}
	}
}

func (s *Server) labelOnce() {
	s.busy.Add(1)
	defer s.busy.Add(-1)
	sent, err := s.labels.Pass(s.workCtx, func() bool { return s.loopCtx.Err() == nil })
	for _, m := range sent {
		outcome := m.Code
		if outcome == "" {
			outcome = m.State
		}
		s.metrics.labelSent(outcome)
		fields := map[string]any{"label_id": m.Label, "version": m.Version, "action": m.Action, "attempt": m.Attempt, "state": m.State}
		if m.Code != "" {
			fields["code"] = m.Code
		}
		if m.Lost {
			fields["lost"] = true
		}
		if m.State == labels.StateDone && !m.Lost {
			s.log.info("label_message", fields)
		} else {
			s.log.warn("label_message", fields)
		}
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		s.log.warn("labels_failed", map[string]any{"code": codeOf(err)})
	}
}

// checkPHI asks PHI, as each tenant, what it prints: whether the address, the key and the tenant are right is seen before anybody publishes.
// It returns for how many tenants something is wrong.
func checkPHI(ctx context.Context, p *PHIConfig, getenv func(string) string, out io.Writer) (int, error) {
	c, err := openPHI(p, getenv)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	wrong := 0
	for _, t := range p.Tenants {
		list, err := c.Capabilities(ctx, t.Tenant)
		if err == nil {
			fmt.Fprintf(out, "phi: tenant %s: answers, and prints %d kinds of bar code\n", t.Tenant, len(list.Symbologies))
			continue
		}
		wrong++
		word := "no usable answer"
		var outage *labels.Outage
		if errors.As(err, &outage) {
			word = outage.Code
		} else if detail, ok := labels.DetailOf(err); ok {
			word = detail.Reason
		}
		fmt.Fprintf(out, "phi: tenant %s: %s\n", t.Tenant, word)
	}
	return wrong, nil
}
