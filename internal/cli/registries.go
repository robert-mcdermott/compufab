package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"

	"compufab/internal/api"
)

// This file has the commands for private images.

func (a *app) registries(ctx context.Context, args []string) error {
	if _, err := parse(a.flags("registries", ""), args, 0); err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var ls []api.ImageLogin
	if err := c.call(ctx, "GET", "/registries", nil, &ls); err != nil {
		return err
	}
	return a.table("REGISTRY\tUSER\tFOR\tLAST USED\tCHANGED BY", func(row func(...any)) {
		for _, l := range ls {
			used := "never"
			if l.UsedAt != nil {
				used = age(*l.UsedAt)
			}
			row(l.Registry, l.User, l.For(), used, l.ChangedBy)
		}
	})
}

// registriesSave makes a login or changes one. What is not named stays.
func (a *app) registriesSave(ctx context.Context, what string, args []string) error {
	fs := a.flags("registries "+what, "NAME [options]")
	user := fs.String("user", "", "`name` to log in with")
	var projects listFlag
	fs.Var(&projects, "project", "`project` that may use these images; may be repeated")
	everyone := fs.Bool("everyone", false, "let all projects use them")
	again := new(bool)
	if what == "change" {
		again = fs.Bool("token", false, "ask for a new token")
	}
	pos, err := parse(fs, args, 1)
	if err != nil {
		return err
	}
	registry, err := api.CleanRegistry(pos[0])
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	var ls []api.ImageLogin
	if err := c.call(ctx, "GET", "/registries", nil, &ls); err != nil {
		return err
	}
	i := slices.IndexFunc(ls, func(l api.ImageLogin) bool { return l.Registry == registry })
	var login api.ImageLoginChange
	switch {
	case what == "add" && i >= 0:
		return fmt.Errorf("there is a login for %s already; to change it: cfab registries change %s", registry, registry)
	case what == "add" && *user == "":
		return errors.New("say with --user which name to log in with")
	case what == "change" && i < 0:
		return fmt.Errorf("there is no login for %s; cfab registries lists those there are", registry)
	case what == "change":
		login = api.ImageLoginChange{User: ls[i].User, Everyone: ls[i].Everyone, Projects: ls[i].Projects}
		if *user == "" && len(projects) == 0 && !*everyone && !*again {
			fs.Usage()
			return errors.New("say what to change")
		}
	}
	ask := what == "add" || *again || *user != "" && *user != login.User
	if *user != "" {
		login.User = *user
	}
	if len(projects) > 0 || *everyone {
		login.Projects, login.Everyone = projects, *everyone
	}
	if err := login.Normalize(registry); err != nil { // Before anybody has to look for the token.
		return err
	}
	if ask {
		if login.Password, err = a.askSecret(ctx, fmt.Sprintf("Token or password of %s at %s: ", login.User, registry), true); err != nil {
			return err
		}
	}
	if err := c.call(ctx, "PUT", "/registries/"+url.PathEscape(registry), login, nil); err != nil {
		return err
	}
	who := "all projects"
	if !login.Everyone {
		who = strings.Join(login.Projects, ", ")
	}
	fmt.Fprintf(a.out, "Saved. Images at %s are for %s.\n", registry, who)
	return nil
}

func (a *app) registriesRemove(ctx context.Context, args []string) error {
	pos, err := parse(a.flags("registries remove", "NAME"), args, 1)
	if err != nil {
		return err
	}
	registry, err := api.CleanRegistry(pos[0])
	if err != nil {
		return err
	}
	c, err := savedClient()
	if err != nil {
		return err
	}
	if err := c.call(ctx, "DELETE", "/registries/"+url.PathEscape(registry), nil, nil); err != nil {
		return err
	}
	fmt.Fprintln(a.out, "Removed. If nothing else needs the token, revoke it at the registry too.\nMachines keep the images that they have downloaded, and now anyone can use them there.")
	return nil
}

// askSecret reads something that must not stay on the screen or in the shell's
// history. A script can send it through a pipe, where it is one line, or all
// there is if it is the only one.
func (a *app) askSecret(ctx context.Context, question string, only bool) (string, error) {
	st, err := os.Stdin.Stat()
	if err != nil {
		return "", err
	}
	person := st.Mode()&os.ModeCharDevice != 0
	if person {
		stty := func(how string) error {
			cmd := exec.Command("stty", how)
			cmd.Stdin = os.Stdin
			return cmd.Run()
		}
		if stty("-echo") == nil {
			defer func() { stty("echo"); fmt.Fprintln(a.err) }()
		} else {
			fmt.Fprintln(a.err, "Note: what you type now can be seen on the screen.")
		}
		fmt.Fprint(a.err, question)
	}
	type answer struct {
		text string
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		if !person && only {
			b, err := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
			got <- answer{string(b), err}
			return
		}
		var line []byte
		for b := make([]byte, 1); ; {
			n, err := os.Stdin.Read(b)
			if n == 1 && b[0] != '\n' {
				line = append(line, b[0])
				continue
			} else if err == io.EOF || n == 1 {
				err = nil
			}
			got <- answer{string(line), err}
			return
		}
	}()
	select {
	case x := <-got:
		if x.text = strings.TrimSpace(x.text); x.text == "" && x.err == nil {
			x.err = errors.New("nothing was entered")
		}
		return x.text, x.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
