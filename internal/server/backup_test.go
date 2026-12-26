package server

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"database/sql"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"compufab/internal/api"
)

func (w *world) serverDir() string { return filepath.Join(w.dir, "server") }

// backup saves the server, which may be running, and returns the file.
func (w *world) backup(outputs bool) string {
	w.t.Helper()
	file := filepath.Join(w.t.TempDir(), "backup")
	f, err := os.Create(file)
	if err != nil {
		w.t.Fatal(err)
	}
	defer f.Close()
	if err := Backup(w.t.Context(), w.serverDir(), f, "1.2.3", outputs); err != nil {
		w.t.Fatal(err)
	}
	return file
}

func restore(t *testing.T, dir, file string, keepQueue bool) (Restored, error) {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	return Restore(t.Context(), dir, f, keepQueue)
}

// replace starts a server from a backup in place of the one there is.
func (w *world) replace(file string, keepQueue bool) Restored {
	w.t.Helper()
	w.stopServer()
	if err := os.Rename(w.serverDir(), filepath.Join(w.t.TempDir(), "old")); err != nil {
		w.t.Fatal(err)
	}
	r, err := restore(w.t, w.serverDir(), file, keepQueue)
	if err != nil {
		w.t.Fatal(err)
	}
	w.startServer()
	return r
}

func everything(steps ...string) api.RunSpec { return api.RunSpec{CPUs: 4, Command: steps} }

// Work that is going on when the server moves to a new home does not notice.
func TestRestoreAtOnce(t *testing.T) {
	w := newWorld(t).up()
	busy := w.submit(script("say:a", "wait:go", "say:b"))
	w.until(busy.ID, api.Running)
	next := w.submit(everything("say:next"))
	r := w.replace(w.backup(true), true)
	if r.Ended != 0 || r.Version != "1.2.3" || r.Database != len(migrations) || r.Replaced != "" {
		t.Fatalf("%+v", r)
	}
	w.ready("node-1")
	w.until(busy.ID, api.Running)
	w.rt.release("go")
	if got := w.log(busy.ID); got != "a\nb\n" {
		t.Fatalf("log: %q", got)
	}
	w.until(next.ID, api.Succeeded)
	if a, b := w.rt.count(busy.ID), w.rt.count(next.ID); a != 1 || b != 1 {
		t.Fatal("started more than once: ", a, b)
	}
}

// Much has happened since the backup was made, and none of it happens again.
func TestRestoreLater(t *testing.T) {
	w := newWorld(t).up()
	done := w.submit(script("write:a.txt=hello", "say:done"))
	w.until(done.ID, api.Succeeded)
	w.eventually("the container to go", func() bool { return !w.rt.exists(done.ID) })
	busy := w.submit(script("say:a", "wait:go"))
	w.until(busy.ID, api.Running)
	once, again := w.submit(everything("say:once")), everything("say:again")
	again.OnNodeLoss = api.Rerun
	twice := w.submit(again)
	var t1 api.JoinToken
	w.must("POST", "/join-tokens", nil, 201, &t1)
	file := w.backup(true)

	w.rt.release("go")
	for _, r := range []api.Run{busy, once, twice} {
		w.until(r.ID, api.Succeeded)
		w.eventually("the container to go", func() bool { return !w.rt.exists(r.ID) })
	}
	later := w.submit(script("wait:never"))
	w.until(later.ID, api.Running)

	if r := w.replace(file, false); r.Ended != 1 {
		t.Fatalf("%+v", r)
	}
	w.ready("node-1")
	if _, b := w.call("GET", "/runs/"+done.ID+"/outputs/a.txt", nil); string(b) != "hello" || w.log(done.ID) != "done\n" {
		t.Fatalf("%s", b)
	}
	if r := w.until(busy.ID, api.Failed); r.Reason != "the node lost track of this run" {
		t.Fatalf("%+v", r)
	}
	if r := w.get(once.ID); r.State != api.Failed || r.Reason != notStartedAgain || w.rt.count(once.ID) != 1 {
		t.Fatalf("%+v", r)
	}
	// What the server does not know still takes up room, until it is stopped.
	w.must("GET", "/runs/"+later.ID, nil, 404, nil)
	w.eventually("the unknown run to show", func() bool {
		n := w.nodeNamed("node-1")
		return len(n.Holds) == 1 && n.Holds[0].Run == "" && n.Holds[0].Name == "Unknown run "+later.ID && n.Reserved.CPUs == 1
	})
	if r := w.get(twice.ID); r.State != api.Queued || !w.rt.running(later.ID) {
		t.Fatalf("%+v", r)
	}
	var stopping api.Run
	if w.must("POST", "/runs/"+later.ID+"/stop", nil, 202, &stopping); stopping.State != api.Stopping {
		t.Fatalf("%+v", stopping)
	}
	w.until(twice.ID, api.Succeeded) // Its owner allows that it runs again.
	if !w.rt.exists(later.ID) {
		t.Fatal("the container of a run that the server does not know was deleted")
	}
	if got := w.log(twice.ID); got != "again\n" || w.rt.count(twice.ID) != 2 {
		t.Fatalf("log: %q", got)
	}
	var n int
	if err := w.srv.store.db.QueryRow(`SELECT (SELECT count(*) FROM join_tokens) + (SELECT count(*) FROM sessions)`).Scan(&n); err != nil || n != 0 {
		t.Fatal("things that work once came back: ", n, err)
	}
	var log []api.AuditEntry
	w.must("GET", "/audit", nil, 200, &log)
	if !slices.ContainsFunc(log, func(e api.AuditEntry) bool { return e.Action == "server.restore" }) {
		t.Fatalf("%+v", log)
	}
}

// Going back to an older version puts the database back that it knew.
func TestRestoreDatabase(t *testing.T) {
	w := newWorld(t).up()
	busy := w.submit(everything("wait:go"))
	w.until(busy.ID, api.Running)
	spec := script("say:again")
	spec.OnNodeLoss = api.Rerun
	next := w.submit(spec)
	file := filepath.Join(w.serverDir(), upgradeCopy)
	if _, err := copyDatabase(filepath.Join(w.serverDir(), "cfab.db"), file); err != nil {
		t.Fatal(err)
	}
	w.rt.release("go")
	w.until(next.ID, api.Succeeded)
	if got := w.log(next.ID); got != "again\n" {
		t.Fatalf("log: %q", got)
	}
	w.eventually("the container to go", func() bool { return !w.rt.exists(next.ID) })

	if _, err := restore(t, w.serverDir(), file, false); err == nil || !strings.Contains(err.Error(), "stop it first") {
		t.Fatal("replaced the database of a running server: ", err)
	}
	w.stopServer()
	r, err := restore(t, w.serverDir(), file, false)
	if err != nil || r.Replaced == "" {
		t.Fatal(r, err)
	}
	w.startServer()
	w.until(next.ID, api.Succeeded)
	if got := w.log(next.ID); got != "again\n" || w.rt.count(next.ID) != 2 { // Not mixed with what the first one said.
		t.Fatalf("log: %q", got)
	}
	w.stopServer()
	if _, err := restore(t, w.serverDir(), r.Replaced, false); err != nil { // And forward again.
		t.Fatal(err)
	}
	w.startServer()
	if w.get(busy.ID).State != api.Succeeded || w.rt.count(busy.ID) != 1 {
		t.Fatalf("%+v", w.get(busy.ID))
	}
}

func TestBadBackups(t *testing.T) {
	w := newWorld(t).up()
	r := w.submit(script("write:a.txt=hello"))
	w.until(r.ID, api.Succeeded)
	w.eventually("the container to go", func() bool { return !w.rt.exists(r.ID) })
	good, err := os.ReadFile(w.backup(true))
	if err != nil {
		t.Fatal(err)
	}
	flipped := bytes.Clone(good)
	flipped[len(flipped)-6] ^= 1 // In the checksum.
	pack := func(files ...string) []byte {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		out := tar.NewWriter(z)
		for i := 0; i < len(files); i += 2 {
			out.WriteHeader(&tar.Header{Name: files[i], Mode: 0o600, Size: int64(len(files[i+1]))})
			out.Write([]byte(files[i+1]))
		}
		out.Close()
		z.Close()
		return b.Bytes()
	}
	ca, err := os.ReadFile(filepath.Join(w.serverDir(), "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	for want, data := range map[string][]byte{
		"not a CompuFab backup":  []byte("hello, this is just some text"),
		"not a CompuFab":         pack("a.txt", "hello"),
		"newer CompuFab (9.9)":   pack("backup.json", `{"format":1,"version":"9.9","database":99}`),
		"a newer CompuFab":       pack("backup.json", `{"format":2,"version":"9.9"}`),
		"damaged or incomplete":  good[:len(good)/2],
		"incomplete: gzip":       flipped,
		"identity is missing":    pack("backup.json", `{"format":1}`),
		`it holds "../evil"`:     pack("backup.json", `{"format":1}`, "../evil", "x"),
		`it holds "logs/../x"`:   pack("backup.json", `{"format":1}`, "logs/../x", "x"),
		"file is not a database": pack("backup.json", `{"format":1}`, "ca.pem", string(ca), "cfab.db", strings.Repeat("x", 5000)),
	} {
		file, dir := filepath.Join(t.TempDir(), "backup"), filepath.Join(t.TempDir(), "server")
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := restore(t, dir, file, false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
		if left, err := os.ReadDir(dir); err != nil || len(left) != 0 {
			t.Errorf("%s: left behind: %v %v", want, left, err)
		}
	}
	if _, err := restore(t, w.serverDir(), w.backup(false), false); err == nil || !strings.Contains(err.Error(), "is not empty") {
		t.Fatal(err)
	}
	if err := Backup(t.Context(), t.TempDir(), &bytes.Buffer{}, "", true); err == nil || !strings.Contains(err.Error(), "no CompuFab server in") {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "small")
	if _, err := restore(t, dir, w.backup(false), false); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(filepath.Join(dir, "outputs")); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
}

func TestOneServerPerDirectory(t *testing.T) {
	w := newWorld(t)
	s, err := Open(w.serverDir(), w.opts)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := s.Serve(t.Context(), l); err == nil || !strings.Contains(err.Error(), "a server is running with the data in") {
		t.Fatal(err)
	}
}

// An upgrade that does not work out changes nothing, and one that does can be
// undone.
func TestUpgradeAndBack(t *testing.T) {
	dir := t.TempDir()
	version := func(name string) (v int) {
		t.Helper()
		db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if _, _, err := Init(filepath.Join(dir, "s")); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "s")
	if _, err := os.Stat(filepath.Join(dir, upgradeCopy)); err == nil {
		t.Fatal("a new database was copied")
	}

	now := len(migrations)
	defer func() { migrations = migrations[:now] }() // This test does not run beside others.
	migrations = append(slices.Clip(migrations), `CREATE TABLE better(x);`, `CREATE TABLE better(x);`)
	if _, err := openStore(dir); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatal(err)
	}
	if a, b := version("cfab.db"), version(upgradeCopy); a != now || b != now {
		t.Fatal("half an upgrade: ", a, b)
	}
	unlock, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	migrations = migrations[:now+1]
	if _, err := openStore(dir); err == nil || !strings.Contains(err.Error(), "stop it first") {
		t.Fatal("upgraded the database of a running server: ", err)
	}
	unlock()
	s, err := openStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	if a, b := version("cfab.db"), version(upgradeCopy); a != now+1 || b != now {
		t.Fatal(a, b)
	}

	migrations = migrations[:now]
	file := filepath.Join(dir, upgradeCopy)
	if _, err := openStore(dir); err == nil || !strings.Contains(err.Error(), "cfab server restore --data "+dir+" "+file) {
		t.Fatal(err)
	}
	if _, err := restore(t, dir, file, false); err != nil {
		t.Fatal(err)
	}
	if s, err = openStore(dir); err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	if _, err := restore(t, dir, filepath.Join(dir, replacedCopy), false); err == nil || version("cfab.db") != now {
		t.Fatal("took a database that is too new: ", err)
	}
}
