/* Copyright © 2026 Mike Brown. All Rights Reserved.
 *
 * See LICENSE file at the root of this package for license terms
 */
package main

import (
	"bufio"
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/mikeb26/spotsh"
	"github.com/mikeb26/spotsh/cmd/spotsh/backend"
	"github.com/mikeb26/spotsh/internal/config"
	"github.com/mikeb26/spotsh/provider"
)

func (c *cli) configMain(args []string) error {
	f := c.flagSet("spotsh config")
	var setDefault *string
	f.Func("default-backend", "Save this backend as the default", func(id string) error {
		setDefault = &id
		return nil
	})
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("unexpected config arguments: %s", strings.Join(f.Args(), " "))
	}

	file, err := config.GlobalFile()
	if err != nil {
		return err
	}
	if setDefault != nil {
		if _, err := c.findBackend(provider.ProviderID(*setDefault)); err != nil {
			return err
		}
		return file.Update(func(settings *config.Settings) error {
			settings.DefaultProvider = provider.ProviderID(*setDefault)
			return nil
		})
	}

	if len(c.backends) == 0 {
		return errNoBackendsToConfigure
	}
	saved, err := file.Load()
	if err != nil {
		return err
	}
	input := bufio.NewReader(c.in)
	currentOS := saved.OperatingSystem()
	if currentOS == spotsh.OsInvalid {
		currentOS = spotsh.DefaultOperatingSystem
	}
	osName, err := c.chooseConfigOS(input, currentOS)
	if err != nil {
		return err
	}
	currentBackend := c.configDefaultBackend(saved.DefaultProvider)
	index, err := c.chooseConfigBackend(input, currentBackend)
	if err != nil {
		return err
	}
	selected := c.backends[index]
	providerID := selected.Provider.ID()
	if err := file.Update(func(settings *config.Settings) error {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		// Keep concurrent changes to a field the user left as shown.
		if osName != currentOS.String() || settings.DefaultOS == saved.DefaultOS {
			settings.DefaultOS = osName
		}
		if providerID != currentBackend || settings.DefaultProvider == saved.DefaultProvider {
			settings.DefaultProvider = providerID
		}
		return nil
	}); err != nil {
		return err
	}
	fmt.Fprintln(c.out, "Global preferences saved.")

	for _, b := range slices.Concat([]backend.Backend{selected}, c.backends[:index], c.backends[index+1:]) {
		answer, err := c.offerConfigEditor(input, b.Provider.ID())
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if answer == "q" {
			return nil
		}
		if answer == "n" {
			continue
		}
		if err := b.Provider.Configure(c.ctx, c.region, input, c.out); err != nil {
			return fmt.Errorf("configure %s: %w", b.Provider.ID(), err)
		}
		fmt.Fprintf(c.out, "Preferences for %s saved.\n", b.Provider.ID())
	}
	return nil
}

func (c *cli) chooseConfigOS(input *bufio.Reader, current spotsh.OperatingSystem) (string, error) {
	fmt.Fprintln(c.out, "Available operating systems for backends with OS selection")
	var choices []string
	for i, os := range current.Values() {
		fmt.Fprintf(c.out, "  %d) %s (%s)\n", i+1, os, os.Description())
		choices = append(choices, os.String())
	}
	index, err := c.chooseConfigValue(input, "Default operating system", choices, current.String())
	if err != nil {
		return "", err
	}
	return choices[index], nil
}

func (c *cli) configDefaultBackend(saved provider.ProviderID) provider.ProviderID {
	if saved != "" {
		if _, err := c.findBackend(saved); err == nil {
			return saved
		}
		fmt.Fprintf(c.out, "Saved default backend %s is unavailable in this build.\n", saved)
	}
	return c.backends[0].Provider.ID()
}

func (c *cli) chooseConfigBackend(input *bufio.Reader, current provider.ProviderID) (int, error) {
	fmt.Fprintln(c.out, "\nAvailable backends")
	var choices []string
	for i, b := range c.backends {
		id := string(b.Provider.ID())
		fmt.Fprintf(c.out, "  %d) %s\n", i+1, id)
		choices = append(choices, id)
	}
	return c.chooseConfigValue(input, "Default backend", choices, string(current))
}

func (c *cli) chooseConfigValue(input *bufio.Reader, label string, choices []string, current string) (int, error) {
	for {
		answer, err := c.promptConfig(input, "%s [%s] (Enter to keep, or choose a number or name): ", label, current)
		if err != nil {
			return 0, err
		}
		answer = cmp.Or(answer, current)
		for i, choice := range choices {
			if answer == choice || answer == strconv.Itoa(i+1) {
				return i, nil
			}
		}
		fmt.Fprintln(c.out, "Choose one of the listed numbers or names.")
	}
}

func (c *cli) offerConfigEditor(input *bufio.Reader, id provider.ProviderID) (string, error) {
	for {
		answer, err := c.promptConfig(input, "Configure %s? [y/N, q to finish]: ", id)
		if err != nil {
			return "", err
		}
		switch strings.ToLower(answer) {
		case "y", "yes":
			return "y", nil
		case "", "n", "no":
			return "n", nil
		case "q", "quit":
			return "q", nil
		}
		fmt.Fprintln(c.out, "Enter yes, no, or q to finish.")
	}
}

func (c *cli) promptConfig(input *bufio.Reader, format string, args ...any) (string, error) {
	if err := c.ctx.Err(); err != nil {
		return "", err
	}
	if _, err := fmt.Fprintf(c.out, format, args...); err != nil {
		return "", err
	}
	line, err := input.ReadString('\n')
	if contextErr := c.ctx.Err(); contextErr != nil {
		return "", contextErr
	}
	if err == io.EOF && len(line) > 0 {
		err = nil
	}
	return strings.TrimSpace(line), err
}
