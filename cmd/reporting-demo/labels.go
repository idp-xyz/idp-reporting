package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	"idp.local/reporting/doctemplates"
	"idp.local/reporting/labels"
	"idp.local/reporting/labels/phi"
	r "idp.local/reporting/reporting"
	"idp.local/reporting/transport/httpapi"
)

// phiKeyEnv holds the key of the PHI that -phi names.
const phiKeyEnv = "REPORTING_DEMO_PHI_KEY"

// labelSender tells PHI what was published, as reporting-server does.
type labelSender struct {
	*labels.Sender
	wake chan struct{}
}

// withLabels mounts the labels on the demo's store. The sender is nil without a PHI: then nothing is published.
func withLabels(next http.Handler, auth httpapi.Authenticate, repo r.Repository, assets *doctemplates.Assets, tenant, address, theirs string) (*labelSender, http.Handler, error) {
	store, ok := repo.(interface {
		labels.Store
		labels.Outbox
	})
	if !ok {
		return nil, next, nil
	}
	parts := httpapi.LabelParts{Store: store}
	if assets != nil {
		parts.Images = assets.Images
	}
	var sender *labelSender
	if address != "" {
		client, e := phi.New(phi.Config{URL: address, Key: os.Getenv(phiKeyEnv), LoopbackHTTP: true, Tenants: map[string]string{tenant: theirs}})
		if e != nil {
			return nil, nil, errors.New("-phi, -phi-tenant or the key in " + phiKeyEnv + " is refused: " + e.Error())
		}
		s, e := labels.NewSender(store, client)
		if e != nil {
			return nil, nil, e
		}
		sender = &labelSender{s, make(chan struct{}, 1)}
		parts.PHI = client
		parts.Wake = func() {
			select {
			case sender.wake <- struct{}{}:
			default:
			}
		}
	}
	handler, e := httpapi.WithLabels(next, auth, parts)
	return sender, handler, e
}

func (s *labelSender) run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.wake:
		}
		sent, e := s.Pass(ctx, func() bool { return ctx.Err() == nil })
		for _, m := range sent {
			log.Printf("label %s version %d: %s, %s %s", m.Label, m.Version, m.Action, m.State, m.Code)
		}
		if e != nil && ctx.Err() == nil {
			log.Print("the labels' messages could not be read or settled")
		}
	}
}
