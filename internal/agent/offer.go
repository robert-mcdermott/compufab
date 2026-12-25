package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"time"

	"compufab/internal/api"
	"compufab/internal/pki"
)

// Offer is the file in which a machine's owner says what the pool may use.
// The server is told what it says but can never change it. Joining a pool
// creates it. An agent that does not find it takes no work, because a file
// that is being replaced can be missing for a moment, and offering the whole
// machine then would be the opposite of what its owner wants.
type Offer struct {
	CPUs   float64   `json:"cpus,omitempty"`   // 0 means all of them.
	Memory api.Bytes `json:"memory,omitempty"` // 0 means all but a tenth.
	// Images limits what may run here, with patterns such as
	// "registry.example.org/*". Empty means any image.
	Images []string `json:"allow_images,omitempty"`
	Paused bool     `json:"paused,omitempty"`
	Evict  bool     `json:"evict,omitempty"` // While paused, stop running work too.
}

func OfferPath(dir string) string { return filepath.Join(dir, "offer.json") }

// LoadOffer reads the owner's offer.
func LoadOffer(dir string) (Offer, error) {
	var o Offer
	data, err := os.ReadFile(OfferPath(dir))
	for range 3 {
		if !errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(20 * time.Millisecond) // It may be being replaced.
		data, err = os.ReadFile(OfferPath(dir))
	}
	if errors.Is(err, os.ErrNotExist) {
		return o, fmt.Errorf("%w (to make a new one: cfab agent offer)", err)
	} else if err != nil {
		return o, err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields() // A misspelled limit must not be ignored.
	if err := d.Decode(&o); err != nil {
		return Offer{}, fmt.Errorf("%s: %w", OfferPath(dir), err)
	}
	if d.Decode(new(any)) != io.EOF {
		return Offer{}, fmt.Errorf("%s: unexpected data at the end", OfferPath(dir))
	}
	return o, o.check()
}

func (o Offer) check() error {
	if o.CPUs < 0 || o.CPUs != 0 && o.CPUs < 0.01 {
		return errors.New("the offer's cpus must be at least 0.01")
	}
	for _, p := range o.Images {
		if _, err := path.Match(p, ""); err != nil || p == "" {
			return fmt.Errorf("the offer allows a bad image pattern, %q", p)
		}
	}
	return nil
}

func (o Offer) Save(dir string) error {
	if err := o.check(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	return pki.WriteFile(OfferPath(dir), append(data, '\n'))
}

// on limits the offer to what the machine really has.
func (o Offer) on(machine api.NodeInfo) api.Offer {
	cpus, mem := float64(machine.CPUs), machine.Memory/10*9
	if o.CPUs > 0 {
		cpus = min(cpus, o.CPUs)
	}
	if o.Memory > 0 {
		mem = min(machine.Memory, o.Memory)
	}
	return api.Offer{Amount: api.Amount{CPUs: cpus, Memory: mem}, Images: o.Images, Paused: o.Paused}
}
