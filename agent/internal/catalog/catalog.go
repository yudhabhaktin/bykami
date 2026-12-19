// Package catalog holds the booth's independent, offline session pricing.
// The kiosk sells a single session under its own stable id, mini.
package catalog

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
)

//go:embed packages.json
var packagesJSON []byte

// ErrNotFound means the kiosk asked for a package that is not on the list.
var ErrNotFound = errors.New("catalog: no such package")

// ReprintIDR is what one extra print costs once the session's included print
// has been claimed.
//
// Reprints are sold separately after a session.
const ReprintIDR = 20_000

// Package is one purchasable session.
type Package struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	PriceIDR int64  `json:"price_idr"`

	// DurationMinutes is how long the customer has in front of the camera, and
	// the kiosk now counts it down on the capture screen.
	//
	// Still not enforced here. The agent refusing a frame because a timer
	// expired would cut a customer off mid-pose with money already taken; the
	// take limit is the hard bound on what a session can cost, and this is the
	// pacing that stops one group holding the booth while a queue forms. The
	// screen reads it from here so the number counted down is the number sold.
	DurationMinutes int `json:"duration_minutes"`

	// TakeLimit is enforced, at capture, because the app owns the shutter.
	TakeLimit int `json:"take_limit"`

	// TemplateID is the default design. The customer can pick another with the
	// same layout; this is what the screen opens on.
	TemplateID string `json:"template_id"`

	// PrintCopies is what the package includes. The selection step enforces it,
	// which is the backstop for a stray file never becoming a free print.
	PrintCopies int `json:"print_copies"`
}

// All returns the catalogue in the order the screen should show it.
func All() ([]Package, error) {
	var out []Package
	if err := json.Unmarshal(packagesJSON, &out); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	for _, p := range out {
		if err := p.validate(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Only returns the single package this booth sells.
//
// The kiosk no longer names one. It has nothing to choose from, so asking it to
// send an id back would be a round trip whose only possible answer is already
// known here — and one more way for the screen and the charge to disagree.
func Only() (Package, error) {
	all, err := All()
	if err != nil {
		return Package{}, err
	}
	if len(all) != 1 {
		// The booth's whole flow assumes it: there is no price list to show and
		// no screen on which a second package could be picked, so a catalogue
		// with two of them would silently sell whichever came first.
		return Package{}, fmt.Errorf("catalog: the booth sells one package, the catalogue has %d", len(all))
	}
	return all[0], nil
}

// Get returns one package by id.
func Get(id string) (Package, error) {
	all, err := All()
	if err != nil {
		return Package{}, err
	}
	for _, p := range all {
		if p.ID == id {
			return p, nil
		}
	}
	return Package{}, fmt.Errorf("%w: %q", ErrNotFound, id)
}

func (p Package) validate() error {
	switch {
	case p.ID == "" || p.Name == "":
		return fmt.Errorf("catalog: package %q is missing an id or name", p.ID)
	case p.PriceIDR <= 0:
		// A free package would open the shutter with no payment, which is the
		// one thing the booth's payment gate exists to prevent.
		return fmt.Errorf("catalog: package %q has no price", p.ID)
	case p.TakeLimit <= 0:
		return fmt.Errorf("catalog: package %q has no take limit", p.ID)
	case p.PrintCopies <= 0:
		return fmt.Errorf("catalog: package %q includes no prints", p.ID)
	case p.TemplateID == "":
		return fmt.Errorf("catalog: package %q has no default template", p.ID)
	}
	return nil
}
