package server

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"compufab/internal/api"
)

// aged is a finished run that left a log and a file, days ago.
func (w *world) aged(days int, steps ...string) string {
	w.t.Helper()
	id := w.submit(script(append(steps, "say:hello", "write:a.txt=results")...)).ID
	w.until(id, api.Succeeded)
	w.eventually("the files", func() bool { r := w.get(id); return r.Outputs != nil && r.Outputs.State == "ready" })
	w.age(id, days)
	return id
}

func (w *world) age(id string, days int) {
	w.t.Helper()
	if _, err := w.srv.store.db.Exec(`UPDATE runs SET saved_at = ? WHERE id = ?`, millis(time.Now().AddDate(0, 0, -days)), id); err != nil {
		w.t.Fatal(err)
	}
}

// files are those of a run on the server's disk, such as "logs/ID-1.log".
func (w *world) files(id string) (out []string) {
	w.t.Helper()
	for _, kind := range []string{"logs", "outputs"} {
		list, err := os.ReadDir(filepath.Join(w.serverDir(), kind))
		if err != nil {
			w.t.Fatal(err)
		}
		for _, f := range list {
			if strings.HasPrefix(f.Name(), id) {
				out = append(out, kind+strings.TrimPrefix(f.Name(), id))
			}
		}
	}
	return out
}

func TestKeepForSomeDays(t *testing.T) {
	w := newWorld(t).up()
	old, fresh := w.aged(40), w.aged(5)
	both := w.files(old)
	if len(both) != 2 {
		t.Fatal(both)
	}

	// Unless someone decides otherwise, everything stays.
	if err := w.srv.deleteOld(time.Now().AddDate(90, 0, 0)); err != nil {
		t.Fatal(err)
	}
	var s api.Storage
	w.must("GET", "/storage", nil, 200, &s)
	if s.Keep != (api.Keep{}) || s.Logs == 0 || s.Outputs == 0 || s.Free == nil || *s.Free <= 0 {
		t.Fatalf("%+v", s)
	}
	if r := w.get(old); r.LogUntil != nil || r.Outputs.Until != nil || !slices.Equal(w.files(old), both) {
		t.Fatalf("%+v", r)
	}

	// A rule that deletes something at once needs a second yes.
	for _, bad := range []api.Keep{{LogDays: -1}, {OutputDays: maxKeepDays + 1}} {
		w.must("PUT", "/storage/keep", bad, 400, nil)
	}
	keep := api.Keep{LogDays: 90, OutputDays: 30}
	status, b := w.call("PUT", "/storage/keep", keep)
	if status != 409 || !strings.Contains(string(b), "the outputs of 1 run right away") || strings.Contains(string(b), "logs") {
		t.Fatal(status, string(b))
	}
	w.must("GET", "/storage", nil, 200, &s)
	if s.Keep != (api.Keep{}) || !slices.Equal(w.files(old), both) {
		t.Fatalf("it changed without a yes: %+v", s)
	}
	w.must("PUT", "/storage/keep?force=1", keep, 204, nil)
	w.eventually("the old outputs to go", func() bool { return w.get(old).Outputs.State == "deleted" })

	r := w.get(old)
	if r.Outputs.DeletedAt == nil || r.Outputs.Files != 1 || r.Outputs.Until != nil || r.LogDeletedAt != nil {
		t.Fatalf("%+v %+v", r, r.Outputs)
	}
	if got := w.files(old); len(got) != 1 || !strings.HasPrefix(got[0], "logs") {
		t.Fatal(got)
	}
	for _, path := range []string{"/outputs", "/outputs.tar", "/outputs/a.txt"} {
		if status, b := w.call("GET", "/runs/"+old+path, nil); status != 410 || !strings.Contains(string(b), "because of their age") {
			t.Fatal(path, status, string(b))
		}
	}
	if !strings.Contains(w.log(old), "hello") {
		t.Fatal("its log is kept for longer")
	}
	in := func(at *time.Time, days int) bool {
		return at != nil && time.Until(*at).Round(time.Hour*3) == time.Duration(days)*24*time.Hour
	}
	if r := w.get(fresh); !in(r.LogUntil, 85) || !in(r.Outputs.Until, 25) || len(w.files(fresh)) != 2 {
		t.Fatalf("%+v %+v", r, r.Outputs)
	}

	// Later the log goes too. The rules outlive a restart.
	w.stopServer()
	w.startServer()
	w.ready("node-1")
	if err := w.srv.deleteOld(time.Now().AddDate(0, 0, 60)); err != nil {
		t.Fatal(err)
	}
	if got := w.files(old); len(got) != 0 {
		t.Fatal(got)
	}
	if got := w.files(fresh); len(got) != 1 {
		t.Fatal(got)
	}
	if status, b := w.call("GET", "/runs/"+old+"/logs", nil); status != 410 || !strings.Contains(string(b), "because of its age") {
		t.Fatal(status, string(b))
	}
	if r := w.get(old); r.State != api.Succeeded || r.LogDeletedAt == nil || r.LogUntil != nil {
		t.Fatalf("the run itself stays on record: %+v", r)
	}

	var log []api.AuditEntry
	w.must("GET", "/audit", nil, 200, &log)
	var did []string
	for _, e := range log {
		if strings.HasPrefix(e.Action, "storage.") {
			did = append(did, e.User+" "+e.Action+" "+e.Target+" "+strings.Split(e.Detail, ",")[0])
		}
	}
	slices.Reverse(did)
	want := []string{"admin storage.keep  logs for 90 days", " storage.delete outputs of 1 run", " storage.delete logs of 1 run", " storage.delete outputs of 1 run"}
	if !slices.Equal(did, want) {
		t.Fatalf("%q", did)
	}
}

// What a node brings after a long absence is new to everybody, however long
// ago the run ended.
func TestAgeCountsFromArrival(t *testing.T) {
	w := newWorld(t).up()
	w.must("PUT", "/storage/keep", api.Keep{LogDays: 7, OutputDays: 7}, 204, nil)
	id := w.aged(0)
	if _, err := w.srv.store.db.Exec(`UPDATE runs SET finished_at = ? WHERE id = ?`, millis(time.Now().AddDate(0, 0, -100)), id); err != nil {
		t.Fatal(err)
	}
	if err := w.srv.deleteOld(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := w.files(id); len(got) != 2 {
		t.Fatal(got)
	}
	// Runs from before this was noted have only their end to go by.
	if _, err := w.srv.store.db.Exec(`UPDATE runs SET saved_at = NULL WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if err := w.srv.deleteOld(time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := w.files(id); len(got) != 0 {
		t.Fatal(got)
	}
}

// Nothing goes while a run is going, or while its files are still on the way.
func TestUnfinishedRunsKeepTheirLogs(t *testing.T) {
	w := newWorld(t).up()
	w.must("PUT", "/storage/keep", api.Keep{LogDays: 1, OutputDays: 1}, 204, nil)
	late := w.aged(9)
	going := w.submit(script("say:first", "wait:go")).ID
	w.until(going, api.Running)
	w.eventually("its log", func() bool { return len(w.files(going)) == 1 })
	waiting := w.submit(api.RunSpec{Name: "later", CPUs: 4, Command: []string{"say:x"}}).ID
	stopped := w.submit(api.RunSpec{Name: "never", CPUs: 4, Command: []string{"say:x"}}).ID
	w.must("POST", "/runs/"+stopped+"/stop", nil, 202, nil)
	if _, err := w.srv.store.db.Exec(`UPDATE runs SET outputs_done = 0 WHERE id = ?`, late); err != nil {
		t.Fatal(err)
	}
	if err := w.srv.deleteOld(time.Now().AddDate(1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if len(w.files(going)) != 1 || len(w.files(late)) != 2 {
		t.Fatal(w.files(going), w.files(late))
	}
	if r := w.get(stopped); r.LogDeletedAt != nil || r.LogUntil != nil {
		t.Fatalf("it never had a log: %+v", r)
	}
	if r := w.get(waiting); r.LogUntil != nil {
		t.Fatalf("%+v", r)
	}
	w.rt.release("go")
	w.until(waiting, api.Succeeded)
}

// Every attempt has a log of its own. One that cannot be deleted does not keep
// the others, and is tried again.
func TestDeleteAllAttempts(t *testing.T) {
	w := newWorld(t).up()
	stuck, other := w.aged(3), w.aged(3)
	second := filepath.Join(w.serverDir(), "logs", api.AssignmentID(other, 2)+".log")
	if err := os.WriteFile(second, []byte("again"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.srv.store.db.Exec(`UPDATE runs SET attempt = 2 WHERE id = ?`, other); err != nil {
		t.Fatal(err)
	}
	log := w.srv.logPath(api.AssignmentID(stuck, 1)) // A directory that is not empty cannot be deleted.
	if err := errors.Join(os.Remove(log), os.MkdirAll(filepath.Join(log, "x"), 0o700)); err != nil {
		t.Fatal(err)
	}
	w.srv.keep.Store(&api.Keep{LogDays: 1})
	if err := w.srv.deleteOld(time.Now()); err == nil {
		t.Fatal("it should complain")
	}
	if got := w.files(other); len(got) != 1 || !strings.HasPrefix(got[0], "outputs") {
		t.Fatal(got)
	}
	if w.get(stuck).LogDeletedAt != nil || w.get(other).LogDeletedAt == nil {
		t.Fatal("only what is gone counts as deleted")
	}
	if err := os.Remove(filepath.Join(log, "x")); err != nil {
		t.Fatal(err)
	}
	if err := w.srv.deleteOld(time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(log); !errors.Is(err, fs.ErrNotExist) || w.get(stuck).LogDeletedAt == nil {
		t.Fatal(err)
	}
}

func TestMembersCannotChangeStorage(t *testing.T) {
	w := newWorld(t).up()
	w.become("mia", "default")
	w.must("GET", "/storage", nil, 403, nil)
	w.must("PUT", "/storage/keep", api.Keep{LogDays: 1}, 403, nil)
}
