package cli

import (
	"flag"
	"io"
	"maps"
	"os"
	"testing"

	"compufab/internal/api"
)

// Changing one setting must leave the others as they are.
func TestTeamSettings(t *testing.T) {
	there := api.TeamAppSettings{Title: "Wiki", CPUs: 2, GPUs: new(int), Env: map[string]string{"A": "1", "B": "2"}}
	apply := func(args ...string) (api.TeamAppSettings, bool) {
		fs := flag.NewFlagSet("", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var s teamSettings
		s.flags(fs)
		fs.BoolVar(&s.NoFiles, "no-files", false, "")
		fs.Var(&s.unset, "no-env", "")
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		out := there
		return out, s.apply(fs, &out)
	}
	got, changed := apply("--memory", "2GiB", "--env", "B=3", "--env", "C=x=y", "--no-env", "A")
	if !changed || got.Title != "Wiki" || got.CPUs != 2 || got.Memory != 2<<30 || got.GPUs != there.GPUs || !maps.Equal(got.Env, map[string]string{"B": "3", "C": "x=y"}) {
		t.Errorf("%v %+v", changed, got)
	}
	if !maps.Equal(there.Env, map[string]string{"A": "1", "B": "2"}) {
		t.Errorf("it changed what was there: %v", there.Env)
	}
	if got, _ := apply("--gpus", "1", "--gpu-model", "A100", "--no-files"); *got.GPUs != 1 || *got.GPUModel != "A100" || !got.NoFiles || got.GPUMemory != nil {
		t.Errorf("%+v", got)
	}
	if _, changed := apply("--secret", "X"); changed {
		t.Error("a secret is not one of the settings")
	}
}

// A script can send several secrets, one per line, or a single long one.
func TestSecretsThroughAPipe(t *testing.T) {
	was := os.Stdin
	defer func() { os.Stdin = was }()
	send := func(text string, names ...string) map[string]string {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		io.WriteString(w, text)
		w.Close()
		os.Stdin = r
		got, err := (&app{err: io.Discard}).askSecrets(t.Context(), names)
		if err != nil {
			return map[string]string{"error": err.Error()}
		}
		return got
	}
	for _, x := range []struct {
		text  string
		names []string
		want  map[string]string
	}{
		{"one\ntwo\n", []string{"A", "B"}, map[string]string{"A": "one", "B": "two"}},
		{"{\n \"key\": 1\n}\n", []string{"A"}, map[string]string{"A": "{\n \"key\": 1\n}"}},
		{"one\n", []string{"A", "B"}, map[string]string{"error": "B: nothing was entered"}},
		{"", nil, map[string]string{}},
	} {
		if got := send(x.text, x.names...); !maps.Equal(got, x.want) {
			t.Errorf("%q: %q, want %q", x.text, got, x.want)
		}
	}
}
