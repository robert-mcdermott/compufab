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
	"regexp"
	"slices"
	"strings"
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
	Disk   api.Bytes `json:"disk,omitempty"`   // 0 means most of what is free.
	// GPUs lists the GPUs that the pool may use, by their IDs or how these
	// begin. Without it, that is all of them. An empty list means none.
	GPUs []string `json:"gpus,omitzero"`
	// Shares are directories that this machine has in common with others, such
	// as a mounted network filesystem, by a name that all of them use. In the
	// path "{user}" stands for the name of the user whose run it is.
	Shares map[string]string `json:"shares,omitempty"`
	// Images limits what may run here, with patterns such as
	// "registry.example.org/*". Empty means any image.
	Images []string `json:"allow_images,omitempty"`
	Paused bool     `json:"paused,omitempty"`
	Evict  bool     `json:"evict,omitempty"` // While paused, stop running work too.

	// Hours are when the machine takes work, such as "mon-fri 18:00-08:00".
	// Without them, it does at all times.
	Hours []string `json:"hours,omitempty"`
	AtEnd string   `json:"at_end,omitempty"` // Finish, which is the usual, or Stop.
	// Warn is how long before the end of the hours users are told that their
	// work will be stopped. From then on the machine takes no new work.
	Warn      api.Duration `json:"warn,omitzero"`
	LendUntil *time.Time   `json:"lend_until,omitempty"` // Until then it takes work outside its hours too.

	changed time.Time // When the file was written.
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
	if st, err := os.Stat(OfferPath(dir)); err == nil {
		o.changed = st.ModTime()
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields() // A misspelled limit must not be ignored.
	if err := d.Decode(&o); err != nil {
		return Offer{}, fmt.Errorf("%s: %w", OfferPath(dir), api.Explain(err))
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
	for name, path := range o.Shares {
		if !api.ShareName.MatchString(name) {
			return fmt.Errorf("the offer has a bad name for a share, %q; use lowercase letters, digits, - and _", name)
		}
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || strings.Count(path, userMark) != strings.Count(path, "{") {
			return fmt.Errorf("the share %s needs an absolute path, not %q", name, path)
		}
	}
	for _, id := range o.GPUs {
		if !gpuID.MatchString(id) {
			return fmt.Errorf("the offer names a bad GPU, %q; use an ID such as GPU-1a2b3c4d, as nvidia-smi -L shows them", id)
		}
	}
	for _, p := range o.Images {
		if _, err := path.Match(p, ""); err != nil || p == "" {
			return fmt.Errorf("the offer allows a bad image pattern, %q", p)
		}
	}
	return o.checkHours()
}

var gpuID = regexp.MustCompile(`^GPU-[0-9a-f][0-9a-f-]{3,35}$`)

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

const userMark = "{user}"

// sharePath is where a share is for one user.
func (o Offer) sharePath(name, user string) (string, error) {
	path, ok := o.Shares[name]
	switch {
	case !ok:
		return "", fmt.Errorf("the machine no longer has the shared storage %s", name)
	case user == "" || user[0] == '.' || strings.ContainsAny(user, `/\`):
		return "", fmt.Errorf("%q cannot be part of a path", user)
	}
	return strings.ReplaceAll(path, userMark, user), nil
}

// shareRoot is the part of a share's path that is the same for everyone.
func shareRoot(path string) string {
	if before, _, ok := strings.Cut(path, userMark); ok {
		return filepath.Dir(before + "x")
	}
	return path
}

// widest is where users may first have something to say on the way to path: the
// part of it that is the same for everyone, or a share that contains it.
func (o Offer) widest(path string) string {
	root := path
	for _, share := range o.Shares {
		r := shareRoot(share)
		if in, err := filepath.Rel(r, path); err == nil && filepath.IsLocal(in) && len(r) < len(root) {
			root = r
		}
	}
	return root
}

// on limits the offer to what the machine really has at this moment. Disk is
// what runs and workspaces could use, and shares are those that are there.
func (o Offer) on(machine api.NodeInfo, disk api.Bytes, shares []string) api.Offer {
	now := o.At(time.Now())
	cpus, mem := float64(machine.CPUs), machine.Memory/10*9
	if o.CPUs > 0 {
		cpus = min(cpus, o.CPUs)
	}
	if o.Memory > 0 {
		mem = min(machine.Memory, o.Memory)
	}
	if o.Disk > 0 {
		disk = o.Disk
	}
	shares = slices.DeleteFunc(slices.Clone(shares), func(s string) bool { return o.Shares[s] == "" })
	return api.Offer{Amount: api.Amount{CPUs: cpus, Memory: mem, Disk: disk, GPUs: countUsable(o.offered(machine.GPUs))}, Images: o.Images, Shares: shares,
		Paused: now.Closed != "", Lending: now.Lending}
}
