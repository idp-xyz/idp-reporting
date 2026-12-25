package server

import (
	"context"
	"errors"
	"fmt"
	"io"

	"idp.local/reporting/labels"
	"idp.local/reporting/labels/phi"
)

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

// checkPHI asks PHI, as each tenant, what it prints: whether the address, the key and the tenant are right is seen before anybody publishes.
// It returns for how many tenants something is wrong. A site without a printer is not wrong: its computers may still be to be connected.
func checkPHI(ctx context.Context, p *PHIConfig, getenv func(string) string, out io.Writer) (int, error) {
	c, err := openPHI(p, getenv)
	if err != nil {
		return 0, err
	}
	defer c.Close()
	wrong := 0
	for _, t := range p.Tenants {
		list, err := c.Capabilities(ctx, t.Tenant)
		if err == nil && !c.Prints(t.Tenant) {
			fmt.Fprintf(out, "phi: tenant %s: answers, and prints %d kinds of bar code; phi.tenants names no site, so nothing is printed from here\n", t.Tenant, len(list.Symbologies))
			continue
		}
		var printers []labels.Printer
		if err == nil {
			printers, err = c.Printers(ctx, t.Tenant)
		}
		if err == nil {
			fmt.Fprintf(out, "phi: tenant %s: answers, and prints %d kinds of bar code; %d printers at its sites\n", t.Tenant, len(list.Symbologies), len(printers))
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
