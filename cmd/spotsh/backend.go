/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/ec2/spot"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend/aws/lambda/microvm"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

func registeredBackends(errOut io.Writer) []backend.Backend {
	return []backend.Backend{spot.New(), microvm.New(errOut)}
}

func (c *cli) selectBackend() error {
	id := spot.ID
	if c.backendHint != nil {
		id = provider.ProviderID(*c.backendHint)
	} else {
		file, err := config.GlobalFile()
		if err != nil {
			return err
		}
		settings, err := file.Load()
		if err != nil {
			return err
		}
		if settings.DefaultProvider != "" {
			id = settings.DefaultProvider
		}
	}

	selected, err := c.findBackend(id)
	if err != nil {
		return err
	}
	c.backend = selected
	return nil
}

func (c *cli) findBackend(id provider.ProviderID) (backend.Backend, error) {
	choices := make([]string, 0, len(c.backends))
	for _, b := range c.backends {
		if b.Provider.ID() == id {
			return b, nil
		}
		choices = append(choices, string(b.Provider.ID()))
	}
	return backend.Backend{}, fmt.Errorf("unknown backend %q (available: %s)", id, strings.Join(choices, ", "))
}
