package agent

import (
	"context"

	"compufab/internal/api"
)

// This file is about private images. The server has the logins for them, and
// gives one to the agent for a single download. It is only ever in memory.

// forbidden says why a run may not use an image, or returns "". The server has
// checked the image's name, but only here can be seen which one that finds. An
// image that others have downloaded stays, and the runtime also finds it by its
// ID, or by a part of its name.
func forbidden(logins []api.LoginRule, image string, names []string, found bool) string {
	if rule := api.LoginFor(logins, image); rule != nil && !rule.Mine {
		return "its project may not use the images at " + rule.Registry
	}
	if !found {
		return ""
	}
	only := "" // A place that is not for this run.
	for _, name := range names {
		if api.Repository(name) == api.Repository(image) {
			return "" // It really is the one that was asked for.
		}
		if rule := api.LoginFor(logins, name); rule != nil && !rule.Mine {
			only = rule.Registry
		}
	}
	switch {
	case only != "":
		return "the image of this name here is from " + only + ", which its project may not use. If you mean another one, give its full name, with the registry"
	case len(names) == 0 && len(logins) > 0:
		return "the image here has no name that says where it is from. Ask for it by its name"
	}
	return ""
}

// awaitLogin asks the server for the login that a run's image needs.
func (m *Manager) awaitLogin(ctx context.Context, r *run) (api.Login, error) {
	if err := m.update(r, func(rec *record) { rec.WantsLogin = true }); err != nil {
		return api.Login{}, err
	}
	for {
		m.mu.Lock()
		l, changed := r.login, m.changed
		r.login = nil
		m.mu.Unlock()
		if l != nil {
			return *l, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return api.Login{}, ctx.Err()
		}
	}
}

// GiveLogin is the server's answer. Without a question it changes nothing.
func (m *Manager) GiveLogin(id string, l api.Login) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return errUnknown
	}
	if !r.rec.WantsLogin || r.rec.State.Final() {
		return nil
	}
	rec := r.rec
	rec.WantsLogin = false
	if err := m.save(rec); err != nil {
		return err
	}
	r.rec, r.login = rec, &l
	m.announce()
	return nil
}
