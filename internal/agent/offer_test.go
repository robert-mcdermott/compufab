package agent

import (
	"os"
	"slices"
	"strings"
	"testing"

	"compufab/internal/api"
)

func TestOffer(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOffer(dir); err == nil {
		t.Fatal("a missing offer must not mean the whole machine")
	}
	for text, problem := range map[string]string{
		`{}`: "", `{"cpus":2,"memory":"4GiB","disk":"50GiB","shares":{"lab":"/mnt/lab","home":"/mnt/home/{user}"}}`: "",
		`{"cpu":2}`: `unknown field`, `{} {}`: "unexpected data", `{"disk":"much"}`: "size", `{"cpus":-1}`: "cpus",
		`{"shares":{"Lab":"/mnt"}}`: "bad name", `{"shares":{"lab":"mnt"}}`: "absolute path", `{"shares":{"lab":"/"}}`: "absolute path",
		`{"shares":{"lab":"/mnt/../etc"}}`: "absolute path", `{"shares":{"lab":"/mnt/{name}"}}`: "absolute path",
	} {
		if err := os.WriteFile(OfferPath(dir), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadOffer(dir); (err == nil) != (problem == "") || err != nil && !strings.Contains(err.Error(), problem) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestOfferShares(t *testing.T) {
	o := Offer{Shares: map[string]string{"lab": "/mnt/lab", "home": "/mnt/home/{user}/files"}}
	if p, err := o.sharePath("home", "ann"); p != "/mnt/home/ann/files" || err != nil {
		t.Error(p, err)
	}
	for _, x := range [][2]string{{"home", ".."}, {"home", "a/b"}, {"home", ""}, {"other", "ann"}} {
		if p, err := o.sharePath(x[0], x[1]); err == nil {
			t.Errorf("%q gives %s", x, p)
		}
	}
	for path, root := range map[string]string{"/mnt/lab": "/mnt/lab", "/mnt/home/{user}/files": "/mnt/home", "/mnt/u-{user}": "/mnt"} {
		if got := shareRoot(path); got != root {
			t.Errorf("%s: %s", path, got)
		}
	}
	machine := api.NodeInfo{CPUs: 8, Memory: 100}
	got := o.on(machine, 70, []string{"lab", "gone"})
	if got.CPUs != 8 || got.Memory != 90 || got.Disk != 70 || !slices.Equal(got.Shares, []string{"lab"}) {
		t.Errorf("%+v", got)
	}
	o.CPUs, o.Memory, o.Disk = 99, 50, 10
	if got := o.on(machine, 70, nil); got.CPUs != 8 || got.Memory != 50 || got.Disk != 10 {
		t.Errorf("%+v", got)
	}
}
